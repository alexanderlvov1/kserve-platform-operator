package fake

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

const statusOp = "Status/r"

func TestLifecycleAndRecording(t *testing.T) {
	ctx := context.Background()
	f := New()
	if _, err := f.Status(ctx, "r"); !errors.Is(err, helm.ErrReleaseNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if err := f.Install(ctx, helm.Request{Name: "r", Version: "v1"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Upgrade(ctx, helm.Request{Name: "r", Version: "v2"}); err != nil {
		t.Fatal(err)
	}
	st, _ := f.Status(ctx, "r")
	if st.Latest.Number != 2 || st.Deployed.AppVersion != "v2" {
		t.Fatalf("state = %+v", st)
	}
	if err := f.Rollback(ctx, "r", 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Rollback(ctx, "r", 0); err == nil {
		t.Error("rollback without explicit revision accepted")
	}
	st, _ = f.Status(ctx, "r")
	if st.Latest.Number != 3 || st.Deployed.AppVersion != "v1" {
		t.Fatalf("after rollback = %+v", st)
	}
	want := []string{statusOp, "Install/r", "Upgrade/r", statusOp, "Rollback/r", "Rollback/r", statusOp}
	if got := f.CallOps(); !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	if err := f.Uninstall(ctx, "r"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Status(ctx, "r"); !errors.Is(err, helm.ErrReleaseNotFound) {
		t.Error("release survived uninstall")
	}
}

func TestInjectedFailureAndPending(t *testing.T) {
	ctx := context.Background()
	f := New()
	f.Seed("r", helm.StatusDeployed, "v1")
	boom := errors.New("boom")
	f.FailNext(OpUpgrade, "r", boom)
	if err := f.Upgrade(ctx, helm.Request{Name: "r", Version: "v2"}); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	st, _ := f.Status(ctx, "r")
	if st.Latest.Status != helm.StatusFailed || st.Deployed == nil || st.Deployed.Number != 1 {
		t.Fatalf("after failed upgrade = %+v", st)
	}
	f.Seed("r", helm.StatusPendingUpgrade, "v2")
	st, _ = f.Status(ctx, "r")
	if st.Latest.Status != helm.StatusPendingUpgrade || st.Deployed.Number != 1 {
		t.Fatalf("pending state = %+v", st)
	}
	f.SetStatus("r", helm.StatusPendingRollback)
	st, _ = f.Status(ctx, "r")
	if st.Latest.Status != helm.StatusPendingRollback {
		t.Fatalf("SetStatus ignored: %+v", st)
	}
	if err := f.Upgrade(ctx, helm.Request{Name: "r", Version: "v2"}); err != nil {
		t.Fatalf("injected error not one-shot: %v", err)
	}
	if f.Count(OpUpgrade) != 2 {
		t.Errorf("upgrade count = %d", f.Count(OpUpgrade))
	}
}

func TestHistoryCapped(t *testing.T) {
	f := New()
	for range 15 {
		f.Seed("r", helm.StatusDeployed, "v1")
	}
	st, _ := f.Status(context.Background(), "r")
	if st.Latest.Number != 15 {
		t.Errorf("latest number %d, want 15", st.Latest.Number)
	}
}
