package observation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeMiningStat(t *testing.T, root string, pid int, name string, flags, ticks, start uint64) {
	t.Helper()
	path := filepath.Join(root, "proc", fmt.Sprint(pid))
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	tail := fmt.Sprintf("R 1 1 1 0 0 %d 0 0 0 0 %d 0 0 0 20 0 1 0 %d", flags, ticks, start)
	if err := os.WriteFile(filepath.Join(path, "stat"), []byte(fmt.Sprintf("%d (%s) %s\n", pid, name, tail)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mockMinerExe(t *testing.T, root string, pid int, executable string) {
	t.Helper()
	path := filepath.Join(root, "proc", fmt.Sprint(pid), "exe")
	if err := os.Symlink(executable, path); err != nil {
		t.Fatal(err)
	}
}

func observeFixtureMiners(t *testing.T, path string, now func() time.Time, wait func(context.Context) error) (int, error) {
	t.Helper()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	return observeMiners(context.Background(), root, now, wait)
}

func TestMinersKnownAndSustainedCPU(t *testing.T) {
	root := t.TempDir()
	writeMiningStat(t, root, 10, "XMRig", 0, 0, 100)
	writeMiningStat(t, root, 11, "renamed (worker)", 0, 0, 101)
	writeMiningStat(t, root, 12, "fast but trusted", 0, 0, 102)
	writeMiningStat(t, root, 13, "short startup burst", 0, 0, 103)
	writeMiningStat(t, root, 14, "restored task", 0, 0, 104)
	writeMiningStat(t, root, 15, "botanist", 0, 0, 105)
	writeMiningStat(t, root, 16, "kworker", procFlagKernelThread, 0, 106)
	mockMinerExe(t, root, 11, "/dev/shm/worker")
	mockMinerExe(t, root, 12, "/usr/bin/worker")
	mockMinerExe(t, root, 13, "/tmp/startup")
	mockMinerExe(t, root, 14, "/opt/worker (deleted)")
	mockMinerExe(t, root, 15, "/opt/nbminer")

	now := time.Now()
	round := 0
	count, err := observeFixtureMiners(t, root, func() time.Time { return now }, func(context.Context) error {
		round++
		now = now.Add(time.Second)
		writeMiningStat(t, root, 11, "renamed (worker)", 0, uint64(90*round), 101)
		writeMiningStat(t, root, 12, "fast but trusted", 0, uint64(100*round), 102)
		writeMiningStat(t, root, 13, "short startup burst", 0, uint64(100+round), 103)
		writeMiningStat(t, root, 14, "restored task", 0, uint64(120*round), 104)
		return nil
	})
	if err != nil || count != 4 || round != 2 {
		t.Fatalf("count=%d rounds=%d err=%v", count, round, err)
	}
}

func TestMinersRejectPIDReuseAndPreservePartialCoverage(t *testing.T) {
	root := t.TempDir()
	writeMiningStat(t, root, 10, "xmr-stak", 0, 0, 100)
	writeMiningStat(t, root, 11, "ordinary", 0, 0, 101)
	writeMiningStat(t, root, 12, "unreadable-exe", 0, 0, 102)
	mockMinerExe(t, root, 11, "/var/tmp/ordinary")
	now := time.Now()
	count, err := observeFixtureMiners(t, root, func() time.Time { return now }, func(context.Context) error {
		now = now.Add(time.Second)
		writeMiningStat(t, root, 11, "new PID occupant", 0, 200, 201)
		return nil
	})
	if err == nil || count != 1 || !strings.Contains(err.Error(), "unreadable samples: 1") {
		t.Fatalf("count=%d err=%v", count, err)
	}
}

func TestMinersLeaveQuietHostsClean(t *testing.T) {
	root := t.TempDir()
	writeMiningStat(t, root, 10, "xmrig-watchdog", 0, 0, 100)
	mockMinerExe(t, root, 10, "/usr/bin/watchdog")
	count, err := observeFixtureMiners(t, root, time.Now, func(context.Context) error {
		t.Fatal("a normal executable does not need CPU sampling")
		return nil
	})
	if err != nil || count != 0 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if count, err := SuspectedMiners(context.Background(), t.TempDir()); err == nil || count != 0 {
		t.Fatalf("missing procfs must be incomplete: count=%d err=%v", count, err)
	}
}

func TestMinerSampleHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitForMinerSample(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
