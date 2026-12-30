package controller

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
)

var conditionTypes = []string{
	platformv1alpha1.ConditionReady,
	platformv1alpha1.ConditionPrerequisitesSatisfied,
	platformv1alpha1.ConditionProgressing,
	platformv1alpha1.ConditionDegraded,
	platformv1alpha1.ConditionObservabilityReady,
}

// state is the object being reconciled plus the last persisted copy, which is the base of each
// status patch.
type state struct {
	cr   *platformv1alpha1.KServePlatform
	base *platformv1alpha1.KServePlatform
	now  func() time.Time
}

func newState(cr *platformv1alpha1.KServePlatform, now func() time.Time) *state {
	return &state{cr: cr, base: cr.DeepCopy(), now: now}
}

// condition returns the condition of the given type, or nil.
func (s *state) condition(t string) *metav1.Condition {
	for i := range s.cr.Status.Conditions {
		if s.cr.Status.Conditions[i].Type == t {
			return &s.cr.Status.Conditions[i]
		}
	}
	return nil
}

// set writes one condition. LastTransitionTime only moves when the status changes, so it also
// measures how long Progressing has been True.
func (s *state) set(t string, status metav1.ConditionStatus, reason, message string) {
	c := metav1.Condition{
		Type: t, Status: status, Reason: reason, Message: message,
		ObservedGeneration: s.cr.Generation, LastTransitionTime: metav1.NewTime(s.now()),
	}
	if old := s.condition(t); old != nil {
		if old.Status == status {
			c.LastTransitionTime = old.LastTransitionTime
		}
		*old = c
		return
	}
	s.cr.Status.Conditions = append(s.cr.Status.Conditions, c)
}

// restamp moves a condition's LastTransitionTime to now without changing its status.
func (s *state) restamp(t string) {
	if c := s.condition(t); c != nil {
		c.LastTransitionTime = metav1.NewTime(s.now())
	}
}

func asStatus(b bool) metav1.ConditionStatus {
	if b {
		return metav1.ConditionTrue
	}
	return metav1.ConditionFalse
}

func (s *state) ready(ok bool, reason, message string) {
	s.set(platformv1alpha1.ConditionReady, asStatus(ok), reason, message)
}

func (s *state) progressing(on bool, reason, message string) {
	if !on {
		reason = platformv1alpha1.ReasonReconciled
	}
	s.set(platformv1alpha1.ConditionProgressing, asStatus(on), reason, message)
}

func (s *state) degraded(on bool, reason, message string) {
	if !on {
		reason = platformv1alpha1.ReasonReconciled
	}
	s.set(platformv1alpha1.ConditionDegraded, asStatus(on), reason, message)
}

// progressingSince returns when Progressing last became True, if it is True.
func (s *state) progressingSince() (time.Time, string, bool) {
	c := s.condition(platformv1alpha1.ConditionProgressing)
	if c == nil || c.Status != metav1.ConditionTrue {
		return time.Time{}, "", false
	}
	return c.LastTransitionTime.Time, c.Reason, true
}

// flush stamps observedGeneration, makes sure all five conditions exist and patches status.
func (s *state) flush(ctx context.Context, c client.Client) error {
	s.cr.Status.ObservedGeneration = s.cr.Generation
	for _, t := range conditionTypes {
		if s.condition(t) == nil {
			s.set(t, metav1.ConditionUnknown, "Reconciling", "Not evaluated yet")
		}
	}
	for i := range s.cr.Status.Conditions {
		s.cr.Status.Conditions[i].ObservedGeneration = s.cr.Generation
	}
	if err := c.Status().Patch(ctx, s.cr, client.MergeFrom(s.base)); err != nil {
		return fmt.Errorf("patch status: %w", err)
	}
	s.base = s.cr.DeepCopy()
	return nil
}
