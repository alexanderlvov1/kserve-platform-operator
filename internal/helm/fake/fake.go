// Package fake is an in-memory helm.Client for unit and envtest tests. It has no clock: revision
// numbers are the only ordering, and tests drive state with Set/Fail helpers.
package fake

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

// Operations recorded in Call.Op.
const (
	OpStatus    = "Status"
	OpInstall   = "Install"
	OpUpgrade   = "Upgrade"
	OpRollback  = "Rollback"
	OpUninstall = "Uninstall"
	OpManifest  = "Manifest"
)

// Call is one recorded client call.
type Call struct {
	Op      string
	Name    string
	Request helm.Request // Install and Upgrade
	// Revision is the explicit target of a Rollback.
	Revision int
}

// Fake implements helm.Client.
type Fake struct {
	mu sync.Mutex
	// Calls holds every call in order, including failed ones.
	Calls []Call
	// Manifests maps release name to the manifest every new revision of it carries.
	Manifests map[string]string
	// Cluster, when set, receives each Install/Upgrade/Rollback manifest by server-side apply, so
	// envtest sees the objects a real release would create.
	Cluster client.Client

	releases map[string][]helm.Revision
	errs     map[string]error // key: op/name
}

var _ helm.Client = (*Fake)(nil)

// New returns an empty Fake.
func New() *Fake {
	return &Fake{
		Manifests: map[string]string{},
		releases:  map[string][]helm.Revision{},
		errs:      map[string]error{},
	}
}

func key(op, name string) string { return op + "/" + name }

// FailNext makes the next call of op on release name return err. Install and Upgrade also leave a
// revision in state failed, as Helm does.
func (f *Fake) FailNext(op, name string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[key(op, name)] = err
}

// SetStatus sets the status of the latest revision, for example helm.StatusPendingUpgrade.
func (f *Fake) SetStatus(name, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h := f.releases[name]; len(h) > 0 {
		h[len(h)-1].Status = status
	}
}

// Seed appends a revision directly, bypassing call recording.
func (f *Fake) Seed(name string, status, appVersion string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.add(name, status, appVersion, nil)
}

// CallOps returns the ordered "Op/name" strings of all calls, for compact assertions.
func (f *Fake) CallOps() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.Calls))
	for i, c := range f.Calls {
		out[i] = key(c.Op, c.Name)
	}
	return out
}

// Count returns how many calls of op were made.
func (f *Fake) Count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.Calls {
		if c.Op == op {
			n++
		}
	}
	return n
}

func (f *Fake) add(name, status, appVersion string, values map[string]any) {
	h := f.releases[name]
	next := 1
	if len(h) > 0 {
		next = h[len(h)-1].Number + 1
	}
	f.releases[name] = append(h, helm.Revision{
		Number: next, Status: status, AppVersion: appVersion, Manifest: f.Manifests[name], Values: values,
	})
	if len(f.releases[name]) > helm.MaxHistory {
		f.releases[name] = f.releases[name][1:]
	}
}

// begin records the call and pops an injected error.
func (f *Fake) begin(c Call) error {
	f.Calls = append(f.Calls, c)
	k := key(c.Op, c.Name)
	err := f.errs[k]
	delete(f.errs, k)
	return err
}

func (f *Fake) Status(_ context.Context, name string) (*helm.ReleaseState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(Call{Op: OpStatus, Name: name}); err != nil {
		return nil, err
	}
	h := f.releases[name]
	if len(h) == 0 {
		return nil, helm.ErrReleaseNotFound
	}
	state := &helm.ReleaseState{Latest: h[len(h)-1], Revisions: slices.Clone(h)}
	for _, rev := range slices.Backward(h) {
		if rev.Status == helm.StatusDeployed {
			state.Deployed = &rev
			break
		}
	}
	return state, nil
}

func (f *Fake) Install(ctx context.Context, req helm.Request) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(Call{Op: OpInstall, Name: req.Name, Request: req}); err != nil {
		f.add(req.Name, helm.StatusFailed, req.Version, req.Values)
		return err
	}
	if len(f.releases[req.Name]) > 0 {
		return fmt.Errorf("install %s: cannot re-use a name that is still in use", req.Name)
	}
	f.add(req.Name, helm.StatusDeployed, req.Version, req.Values)
	return f.apply(ctx, req.Name, f.Manifests[req.Name])
}

func (f *Fake) Upgrade(ctx context.Context, req helm.Request) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(Call{Op: OpUpgrade, Name: req.Name, Request: req}); err != nil {
		f.add(req.Name, helm.StatusFailed, req.Version, req.Values)
		return err
	}
	h := f.releases[req.Name]
	if len(h) == 0 {
		return fmt.Errorf("upgrade %s: has no deployed releases", req.Name)
	}
	for i := range h {
		if h[i].Status == helm.StatusDeployed {
			h[i].Status = "superseded"
		}
	}
	f.add(req.Name, helm.StatusDeployed, req.Version, req.Values)
	return f.apply(ctx, req.Name, f.Manifests[req.Name])
}

func (f *Fake) Rollback(ctx context.Context, name string, revision int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(Call{Op: OpRollback, Name: name, Revision: revision}); err != nil {
		return err
	}
	if revision <= 0 {
		return errors.New("explicit revision required")
	}
	h := f.releases[name]
	idx := slices.IndexFunc(h, func(r helm.Revision) bool { return r.Number == revision })
	if idx < 0 {
		return fmt.Errorf("rollback %s: revision %d not found", name, revision)
	}
	target := h[idx]
	for i := range h {
		if h[i].Status == helm.StatusDeployed {
			h[i].Status = "superseded"
		}
	}
	f.add(name, helm.StatusDeployed, target.AppVersion, target.Values)
	return f.apply(ctx, name, target.Manifest)
}

func (f *Fake) Uninstall(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(Call{Op: OpUninstall, Name: name}); err != nil {
		return err
	}
	delete(f.releases, name)
	return nil
}

func (f *Fake) Manifest(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(Call{Op: OpManifest, Name: name}); err != nil {
		return "", err
	}
	h := f.releases[name]
	for _, rev := range slices.Backward(h) {
		if rev.Status == helm.StatusDeployed {
			return rev.Manifest, nil
		}
	}
	return "", helm.ErrReleaseNotFound
}

func (f *Fake) apply(ctx context.Context, name, manifest string) error {
	if f.Cluster == nil || manifest == "" {
		return nil
	}
	if err := ApplyManifest(ctx, f.Cluster, manifest); err != nil {
		return fmt.Errorf("apply fixture of %s: %w", name, err)
	}
	return nil
}

// ApplyManifest server-side applies every object of a multi-document manifest.
func ApplyManifest(ctx context.Context, c client.Client, manifest string) error {
	reader := utilyaml.NewYAMLReader(bufio.NewReader(strings.NewReader(manifest)))
	for {
		doc, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		obj := map[string]any{}
		if err := yaml.Unmarshal(doc, &obj); err != nil {
			return err
		}
		if len(obj) == 0 {
			continue
		}
		u := &unstructured.Unstructured{Object: obj}
		if err := c.Patch(ctx, u, client.Apply, client.FieldOwner("fake-helm"), client.ForceOwnership); err != nil { //nolint:staticcheck // SA1019: server-side apply of typed objects has no non-deprecated equivalent without generated apply configurations
			return fmt.Errorf("apply %s %s/%s: %w", u.GetKind(), u.GetNamespace(), u.GetName(), err)
		}
	}
}
