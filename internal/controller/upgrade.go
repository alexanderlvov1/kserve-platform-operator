package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"golang.org/x/mod/semver"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

const (
	// pollInterval is how often release status and workload readiness are re-checked while
	// Progressing, because Helm calls do not wait.
	pollInterval = 15 * time.Second
	// steadyInterval is the safety resync when nothing is changing. Drift, bootstrapped namespace
	// objects and release Deployments are watched, so this only covers missed events and
	// prerequisite changes that no watch observes.
	steadyInterval = 10 * time.Minute

	backoffBase = time.Minute
	backoffCap  = time.Hour

	valueTrue = "true"

	// ManagedLabel is set on every object rendered by the charts (see helm.PostRenderer).
	ManagedLabel = "platform.kserveplatform.io/managed"
)

// backoff returns the wait after the given number of consecutive failures: 1m, doubling, cap 1h.
func backoff(attempts int32) time.Duration {
	d := backoffBase
	for i := int32(1); i < attempts && d < backoffCap; i++ {
		d *= 2
	}
	return min(d, backoffCap)
}

func (r *KServePlatformReconciler) releaseState(ctx context.Context, name string) (*helm.ReleaseState, error) {
	st, err := r.Helm.Status(ctx, name)
	if errors.Is(err, helm.ErrReleaseNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get status of release %s: %w", name, err)
	}
	return st, nil
}

func deployedAppVersion(st *helm.ReleaseState) string {
	if st == nil || st.Deployed == nil {
		return ""
	}
	return st.Deployed.AppVersion
}

func isPending(status string) bool {
	return status == helm.StatusPendingInstall || status == helm.StatusPendingUpgrade || status == helm.StatusPendingRollback
}

// isDowngrade uses the same semver ordinal as the CRD's CEL rule, and falls back to semver
// comparison for versions outside the supported list.
func isDowngrade(versions []string, to, from string) bool {
	a, b := helm.Ordinal(versions, to), helm.Ordinal(versions, from)
	if a < 0 || b < 0 {
		return semver.Compare(to, from) < 0
	}
	return a < b
}

// sameContent is true when two revisions carry the same appVersion and the same user values.
// Unknown values (nil) never count as a difference.
func sameContent(a, b helm.Revision) bool {
	return a.AppVersion == b.AppVersion && !valuesDiffer(&a, b.Values)
}

// rollbackTarget picks the explicit revision to roll back to. After a failed or pending upgrade
// that is the last deployed revision. After an upgrade that Helm completed but whose workloads
// never became ready, the latest revision is itself deployed, so it is the newest superseded
// revision whose appVersion or values differ from it (a values-only change keeps the appVersion).
func rollbackTarget(st *helm.ReleaseState) (int, bool) {
	if st.Latest.Status != helm.StatusDeployed {
		if st.Deployed != nil {
			return st.Deployed.Number, true
		}
		return 0, false
	}
	for _, rev := range slices.Backward(st.Revisions) {
		if rev.Number < st.Latest.Number && rev.Status == "superseded" && !sameContent(rev, st.Latest) {
			return rev.Number, true
		}
	}
	return 0, false
}

// failureBlocked reports whether a failed attempt at this version and generation is still
// inside its backoff window, and how long remains.
func (r *KServePlatformReconciler) failureBlocked(cr *platformv1alpha1.KServePlatform) (time.Duration, bool) {
	lf := cr.Status.LastFailedUpgrade
	if lf == nil || lf.Version != string(cr.Spec.Version) || lf.Generation != cr.Generation {
		return 0, false
	}
	remaining := lf.Time.Add(backoff(lf.Attempts)).Sub(r.now())
	return remaining, remaining > 0
}

func (r *KServePlatformReconciler) recordFailure(s *state) {
	attempts := int32(1)
	if lf := s.cr.Status.LastFailedUpgrade; lf != nil && lf.Version == string(s.cr.Spec.Version) && lf.Generation == s.cr.Generation {
		attempts = lf.Attempts + 1
	}
	s.cr.Status.LastFailedUpgrade = &platformv1alpha1.FailedUpgrade{
		Version: string(s.cr.Spec.Version), Generation: s.cr.Generation,
		Time: metav1.NewTime(r.now()), Attempts: attempts,
	}
}

// reconcileReleases drives kserve-crd, kserve-resources and, once the workloads are ready,
// kserve-runtime-configs to spec.version. Every Helm call is
// non-blocking: Progressing is patched first, the call is issued, and the next reconcile polls.
func (r *KServePlatformReconciler) reconcileReleases(ctx context.Context, s *state) (ctrl.Result, error) {
	cr := s.cr
	version := string(cr.Spec.Version)

	crdSt, err := r.releaseState(ctx, helm.ChartCRD)
	if err != nil {
		return ctrl.Result{}, err
	}
	resSt, err := r.releaseState(ctx, helm.ChartResources)
	if err != nil {
		return ctrl.Result{}, err
	}
	rtSt, err := r.releaseState(ctx, helm.ChartRuntimeConfigs)
	if err != nil {
		return ctrl.Result{}, err
	}
	installed := deployedAppVersion(resSt)
	cr.Status.InstalledVersion = installed

	if installed != "" && isDowngrade(r.versions(), version, installed) {
		msg := fmt.Sprintf("Version %s is older than installed %s; downgrades are not supported", version, installed)
		s.ready(false, platformv1alpha1.ReasonDowngradeRejected, msg)
		s.progressing(false, "", "")
		s.degraded(true, platformv1alpha1.ReasonDowngradeRejected, msg)
		return ctrl.Result{RequeueAfter: steadyInterval}, nil
	}

	for _, rel := range []struct {
		name string
		st   *helm.ReleaseState
	}{{helm.ChartCRD, crdSt}, {helm.ChartResources, resSt}, {helm.ChartRuntimeConfigs, rtSt}} {
		if rel.st != nil && isPending(rel.st.Latest.Status) {
			return r.recoverPending(ctx, s, rel.name, rel.st)
		}
		if rel.st != nil && rel.st.Latest.Status == helm.StatusFailed && !failedSameVersionRepair(rel.st) && cr.Status.LastFailedUpgrade == nil {
			// A failure whose recovery was interrupted, for example by an operator restart. Once
			// a failure is recorded the branch is skipped: failureBlocked gates the retry for this
			// version and generation, and a later Upgrade retries from the failed state.
			return r.failRelease(ctx, s, rel.name, errors.New("release left in failed state"))
		}
	}

	if remaining, blocked := r.failureBlocked(cr); blocked {
		reason := platformv1alpha1.ReasonUpgradeFailed
		if installed == "" {
			reason = platformv1alpha1.ReasonInstallFailed
		}
		msg := fmt.Sprintf("Version %s failed; not retrying until the spec changes or %s", version, r.now().Add(remaining).UTC().Format(time.RFC3339))
		s.ready(false, reason, msg)
		s.progressing(false, "", "")
		s.degraded(true, reason, msg)
		return ctrl.Result{RequeueAfter: remaining}, nil
	}

	values, err := r.desiredValues(cr)
	if err != nil {
		return ctrl.Result{}, err
	}
	needCRD := crdSt == nil || deployedAppVersion(crdSt) != version
	// A change of profile, deployment mode or gpu at the same version is an Upgrade too.
	needRes := resSt == nil || installed != version || valuesDiffer(resSt.Deployed, values)
	if needCRD || needRes {
		return r.applyReleases(ctx, s, crdSt, resSt, needCRD, needRes)
	}

	if res, done, err := r.repairDrift(ctx, s, crdSt, resSt, rtSt, values); done || err != nil {
		return res, err
	}
	return r.pollReadiness(ctx, s, rtSt)
}

func (r *KServePlatformReconciler) desiredValues(cr *platformv1alpha1.KServePlatform) (map[string]any, error) {
	values, err := r.values()(helm.ValuesInput{
		Version: string(cr.Spec.Version), Profile: string(cr.Spec.Profile), DeploymentMode: string(cr.Spec.DeploymentMode),
		GPU: cr.Spec.GPU.Enabled, Observability: cr.Spec.Observability.Enabled,
	})
	if err != nil {
		return nil, fmt.Errorf("build values: %w", err)
	}
	return values, nil
}

// valuesDiffer compares desired values with those of the deployed revision. Unknown values (nil)
// never count as a difference. Both sides are normalised through JSON, as Helm stores them.
func valuesDiffer(deployed *helm.Revision, desired map[string]any) bool {
	if deployed == nil || deployed.Values == nil {
		return false
	}
	a, _ := json.Marshal(deployed.Values)
	b, _ := json.Marshal(desired)
	return !bytes.Equal(a, b)
}

// failedSameVersionRepair is true when the latest revision failed but carries the deployed
// version: a failed drift repair or values change. It is retried, never rolled back.
func failedSameVersionRepair(st *helm.ReleaseState) bool {
	return st.Deployed != nil && st.Latest.AppVersion == st.Deployed.AppVersion
}

func (r *KServePlatformReconciler) applyReleases(ctx context.Context, s *state, crdSt, resSt *helm.ReleaseState, needCRD, needRes bool) (ctrl.Result, error) {
	cr := s.cr
	version := string(cr.Spec.Version)
	log := logf.FromContext(ctx)

	reason := platformv1alpha1.ReasonUpgrading
	if resSt == nil {
		reason = platformv1alpha1.ReasonInstalling
	}
	msg := fmt.Sprintf("%s KServe %s", reason, version)
	s.progressing(true, reason, msg)
	// The readiness timeout counts from this attempt, not from an earlier Progressing period.
	s.restamp(platformv1alpha1.ConditionProgressing)
	s.ready(false, reason, msg)
	s.degraded(false, "", "")
	if err := s.flush(ctx, r.Client); err != nil {
		return ctrl.Result{}, err
	}

	if needCRD {
		req := helm.Request{Name: helm.ChartCRD, Version: version}
		var err error
		if crdSt == nil {
			err = r.Helm.Install(ctx, req)
		} else {
			err = r.Helm.Upgrade(ctx, req)
		}
		if err != nil {
			log.Error(err, "Helm call failed", "release", helm.ChartCRD, "version", version)
			return r.failRelease(ctx, s, helm.ChartCRD, err)
		}
	}
	if needRes {
		values, err := r.desiredValues(cr)
		if err != nil {
			return ctrl.Result{}, err
		}
		req := helm.Request{Name: helm.ChartResources, Version: version, Values: values}
		if resSt == nil {
			err = r.Helm.Install(ctx, req)
		} else {
			err = r.Helm.Upgrade(ctx, req)
		}
		if err != nil {
			log.Error(err, "Helm call failed", "release", helm.ChartResources, "version", version)
			return r.failRelease(ctx, s, helm.ChartResources, err)
		}
	}
	log.Info("Applied Helm releases", "version", version, "reason", reason)
	return ctrl.Result{RequeueAfter: pollInterval}, nil
}

// failRelease handles a failed Helm call, a failed state found on a later reconcile, or a
// readiness timeout. A release with no deployed revision is uninstalled so the next attempt is a
// clean install. kserve-resources and kserve-runtime-configs with a deployed revision are rolled
// back to an explicit revision. kserve-crd is forward-only and is never rolled back.
func (r *KServePlatformReconciler) failRelease(ctx context.Context, s *state, name string, cause error) (ctrl.Result, error) {
	cr := s.cr
	version := string(cr.Spec.Version)
	log := logf.FromContext(ctx)

	st, err := r.releaseState(ctx, name)
	if err != nil {
		return ctrl.Result{}, err
	}
	r.recordFailure(s)

	var reason, msg string
	switch {
	case st == nil || st.Deployed == nil:
		reason = platformv1alpha1.ReasonInstallFailed
		msg = fmt.Sprintf("Install of %s %s failed: %v", name, version, cause)
		if st != nil {
			if err := r.Helm.Uninstall(ctx, name); err != nil {
				return ctrl.Result{}, fmt.Errorf("uninstall failed release %s: %w", name, err)
			}
		}
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, "InstallFailed", "%s", msg)
	case name == helm.ChartResources || name == helm.ChartRuntimeConfigs:
		reason = platformv1alpha1.ReasonUpgradeFailed
		msg = fmt.Sprintf("Upgrade of %s to %s failed: %v", name, version, cause)
		target, ok := rollbackTarget(st)
		if !ok {
			reason = platformv1alpha1.ReasonReleaseStuck
			msg += "; no earlier revision to roll back to"
			r.Recorder.Eventf(cr, corev1.EventTypeWarning, reason, "%s", msg)
			break
		}
		s.progressing(true, platformv1alpha1.ReasonRollingBack, fmt.Sprintf("Rolling back %s to revision %d", name, target))
		if err := s.flush(ctx, r.Client); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Helm.Rollback(ctx, name, target); err != nil {
			reason = platformv1alpha1.ReasonReleaseStuck
			msg += fmt.Sprintf("; rollback to revision %d failed: %v", target, err)
			r.Recorder.Eventf(cr, corev1.EventTypeWarning, reason, "%s", msg)
			break
		}
		msg += fmt.Sprintf("; rolled back to revision %d", target)
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, "RolledBack", "%s", msg)
	default:
		reason = platformv1alpha1.ReasonUpgradeFailed
		msg = fmt.Sprintf("Upgrade of %s to %s failed: %v; CRDs are never rolled back", name, version, cause)
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, reason, "%s", msg)
	}
	log.Info("Release failed", "release", name, "version", version, "reason", reason)

	if fresh, err := r.releaseState(ctx, helm.ChartResources); err == nil {
		cr.Status.InstalledVersion = deployedAppVersion(fresh)
	}
	s.ready(false, reason, msg)
	s.progressing(false, "", "")
	s.degraded(true, reason, msg)
	return ctrl.Result{RequeueAfter: backoff(cr.Status.LastFailedUpgrade.Attempts)}, nil
}

// recoverPending handles a release stuck in a pending-* state, for example after an operator
// crash during a Helm call. Nothing is touched until the state has lasted past the timeout.
func (r *KServePlatformReconciler) recoverPending(ctx context.Context, s *state, name string, st *helm.ReleaseState) (ctrl.Result, error) {
	cr := s.cr
	status := st.Latest.Status
	reason := map[string]string{
		helm.StatusPendingInstall:  platformv1alpha1.ReasonInstalling,
		helm.StatusPendingUpgrade:  platformv1alpha1.ReasonUpgrading,
		helm.StatusPendingRollback: platformv1alpha1.ReasonRollingBack,
	}[status]
	msg := fmt.Sprintf("Release %s is in state %s", name, status)

	since, _, tracking := s.progressingSince()
	if !tracking {
		s.progressing(true, reason, msg)
		s.ready(false, reason, msg)
		return ctrl.Result{RequeueAfter: pollInterval}, nil
	}
	if r.now().Sub(since) <= r.readinessTimeout() {
		s.ready(false, reason, msg)
		return ctrl.Result{RequeueAfter: pollInterval}, nil
	}

	stuck := fmt.Sprintf("%s for longer than %s", msg, r.readinessTimeout())
	switch {
	case status == helm.StatusPendingInstall:
		if err := r.Helm.Uninstall(ctx, name); err != nil {
			return ctrl.Result{}, fmt.Errorf("uninstall stuck release %s: %w", name, err)
		}
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, platformv1alpha1.ReasonReleaseStuck, "%s; uninstalled to retry", stuck)
		s.ready(false, platformv1alpha1.ReasonReleaseStuck, stuck)
		s.progressing(false, "", "")
		s.degraded(true, platformv1alpha1.ReasonReleaseStuck, stuck+"; uninstalled to retry")
	case name == helm.ChartCRD || st.Deployed == nil:
		// kserve-crd is forward-only, and a release with no deployed revision has nothing to roll back to.
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, platformv1alpha1.ReasonReleaseStuck, "%s", stuck)
		s.ready(false, platformv1alpha1.ReasonReleaseStuck, stuck)
		s.progressing(false, "", "")
		s.degraded(true, platformv1alpha1.ReasonReleaseStuck, stuck)
	default:
		s.progressing(true, platformv1alpha1.ReasonRollingBack, fmt.Sprintf("Rolling back %s to revision %d", name, st.Deployed.Number))
		if err := s.flush(ctx, r.Client); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Helm.Rollback(ctx, name, st.Deployed.Number); err != nil {
			return ctrl.Result{}, fmt.Errorf("roll back stuck release %s: %w", name, err)
		}
		r.recordFailure(s)
		recovered := fmt.Sprintf("%s; rolled back to revision %d", stuck, st.Deployed.Number)
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, platformv1alpha1.ReasonRecoveredPendingRelease, "%s", recovered)
		s.ready(false, platformv1alpha1.ReasonRecoveredPendingRelease, recovered)
		s.progressing(false, "", "")
		s.degraded(true, platformv1alpha1.ReasonRecoveredPendingRelease, recovered)
	}
	return ctrl.Result{RequeueAfter: pollInterval}, nil
}

// applyRuntimeConfigs installs or upgrades kserve-runtime-configs once kserve-resources is ready,
// since the ClusterServingRuntimes are validated by the KServe webhook. It returns done=true when
// a Helm call was issued or failed, so the next reconcile observes the result.
func (r *KServePlatformReconciler) applyRuntimeConfigs(ctx context.Context, s *state, rtSt *helm.ReleaseState) (ctrl.Result, bool, error) {
	version := string(s.cr.Spec.Version)
	values := helm.RuntimeConfigsValues()
	if rtSt != nil && deployedAppVersion(rtSt) == version && !valuesDiffer(rtSt.Deployed, values) {
		return ctrl.Result{}, false, nil
	}

	reason := platformv1alpha1.ReasonUpgrading
	if rtSt == nil {
		reason = platformv1alpha1.ReasonInstalling
	}
	msg := fmt.Sprintf("%s KServe runtime configs %s", reason, version)
	s.progressing(true, reason, msg)
	s.restamp(platformv1alpha1.ConditionProgressing)
	s.ready(false, reason, msg)
	s.degraded(false, "", "")
	if err := s.flush(ctx, r.Client); err != nil {
		return ctrl.Result{}, true, err
	}

	req := helm.Request{Name: helm.ChartRuntimeConfigs, Version: version, Values: values}
	var err error
	if rtSt == nil {
		err = r.Helm.Install(ctx, req)
	} else {
		err = r.Helm.Upgrade(ctx, req)
	}
	if err != nil {
		logf.FromContext(ctx).Error(err, "Helm call failed", "release", helm.ChartRuntimeConfigs, "version", version)
		res, ferr := r.failRelease(ctx, s, helm.ChartRuntimeConfigs, err)
		return res, true, ferr
	}
	logf.FromContext(ctx).Info("Applied Helm release", "release", helm.ChartRuntimeConfigs, "version", version, "reason", reason)
	return ctrl.Result{RequeueAfter: pollInterval}, true, nil
}

// pollReadiness runs once kserve-crd and kserve-resources are deployed at spec.version.
func (r *KServePlatformReconciler) pollReadiness(ctx context.Context, s *state, rtSt *helm.ReleaseState) (ctrl.Result, error) {
	ready, msg, err := r.workloadsReady(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	if ready {
		if res, done, err := r.applyRuntimeConfigs(ctx, s, rtSt); done || err != nil {
			return res, err
		}
		s.cr.Status.LastFailedUpgrade = nil
		s.ready(true, platformv1alpha1.ReasonReconciled, msg)
		s.progressing(false, "", "")
		rejected, err := r.reconcileNamespaces(ctx, s)
		if err != nil {
			return ctrl.Result{}, err
		}
		r.reportRejectedNamespaces(s, rejected)
		if err := r.reconcileObservability(ctx, s); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: steadyInterval}, nil
	}

	since, reason, progressing := s.progressingSince()
	if progressing && r.now().Sub(since) > r.readinessTimeout() {
		cause := fmt.Errorf("workloads not ready after %s: %s", r.readinessTimeout(), msg)
		if reason == platformv1alpha1.ReasonInstalling || reason == platformv1alpha1.ReasonUpgrading {
			return r.failRelease(ctx, s, helm.ChartResources, cause)
		}
		s.ready(false, platformv1alpha1.ReasonReleaseStuck, cause.Error())
		s.progressing(false, "", "")
		s.degraded(true, platformv1alpha1.ReasonReleaseStuck, cause.Error())
		return ctrl.Result{RequeueAfter: steadyInterval}, nil
	}
	s.ready(false, platformv1alpha1.ReasonNotReady, msg)
	return ctrl.Result{RequeueAfter: pollInterval}, nil
}

// workloadsReady is true when the release namespace has managed Deployments and all are Available.
func (r *KServePlatformReconciler) workloadsReady(ctx context.Context) (bool, string, error) {
	list := &appsv1.DeploymentList{}
	if err := r.Reader.List(ctx, list, client.InNamespace(r.KServeNamespace), client.MatchingLabels{ManagedLabel: valueTrue}); err != nil {
		return false, "", fmt.Errorf("list Deployments in %s: %w", r.KServeNamespace, err)
	}
	if len(list.Items) == 0 {
		return false, fmt.Sprintf("No managed Deployments found in namespace %s yet", r.KServeNamespace), nil
	}
	for i := range list.Items {
		if !deploymentIsAvailable(&list.Items[i]) {
			return false, fmt.Sprintf("Deployment %s/%s is not Available", list.Items[i].Namespace, list.Items[i].Name), nil
		}
	}
	return true, fmt.Sprintf("All %d KServe Deployments are Available", len(list.Items)), nil
}
