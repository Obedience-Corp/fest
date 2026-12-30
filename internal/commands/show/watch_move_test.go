package show

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func movableFestival(t *testing.T) (root, planning string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "festivals")
	planning = filepath.Join(root, "planning", "due-dates-DD0001")
	for _, dir := range []string{filepath.Join(root, ".festival"), filepath.Join(root, "active"), filepath.Join(planning, "001_BUILD"), filepath.Join(planning, ".fest")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"fest.yaml":               "version: \"1.0\"\nmetadata:\n  id: DD0001\n  name: due-dates\n",
		"FESTIVAL_GOAL.md":        "# Goal\n",
		"001_BUILD/PHASE_GOAL.md": "# Build\n",
	} {
		if err := os.WriteFile(filepath.Join(planning, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, planning
}

func TestRefreshFestival_FollowsPromotion(t *testing.T) {
	root, planning := movableFestival(t)
	festival, err := DetectCurrentFestival(t.Context(), planning, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := refreshFestival(t.Context(), festival); got.Path != festival.Path {
		t.Fatalf("path changed without a move: %s", got.Path)
	}

	active := filepath.Join(root, "active", filepath.Base(planning))
	if err := os.Rename(planning, active); err != nil {
		t.Fatal(err)
	}
	got := refreshFestival(t.Context(), festival)
	if filepath.Base(filepath.Dir(got.Path)) != "active" || got.Status != "active" {
		t.Fatalf("after promotion: path %s, status %q", got.Path, got.Status)
	}
}

func TestRefreshFestival_KeepsLastStateWhenGone(t *testing.T) {
	root, planning := movableFestival(t)
	festival, err := DetectCurrentFestival(t.Context(), planning, "")
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "active", "due-dates-DD0001-copy")
	if err := os.Rename(planning, other); err != nil {
		t.Fatal(err)
	}
	if got := refreshFestival(t.Context(), festival); got != festival {
		t.Fatalf("switched to a different festival: %s", got.Path)
	}
}

func TestWatchFestival_KeepsUpdatingAfterPromotion(t *testing.T) {
	root, planning := movableFestival(t)
	festival, err := DetectCurrentFestival(t.Context(), planning, "")
	if err != nil {
		t.Fatal(err)
	}

	out := &syncBuffer{}
	stdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			_, _ = out.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- WatchFestival(ctx, festival, WatchOptions{}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("watch: %v", err)
		}
		os.Stdout = stdout
		_ = w.Close()
		<-copied
	})

	waitFor := func(text string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(out.String(), text) {
			if time.Now().After(deadline) {
				t.Fatalf("watch never showed %q", text)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("001_BUILD")
	time.Sleep(100 * time.Millisecond)

	active := filepath.Join(root, "active", filepath.Base(planning))
	if err := os.Rename(planning, active); err != nil {
		t.Fatal(err)
	}
	waitFor("active")

	if err := os.MkdirAll(filepath.Join(active, "002_CHECK"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(active, "002_CHECK", "PHASE_GOAL.md"), []byte("# Check\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor("002_CHECK")
}
