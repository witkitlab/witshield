package observation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	minerSampleInterval = time.Second
	// Procfs on the supported Linux amd64 and arm64 platforms reports
	// user/system CPU time in 100 ticks per second.
	procTicksPerSecond   = 100
	minerCPUFraction     = 0.80
	procFlagKernelThread = 0x00200000
)

type miningSample struct {
	startTime uint64
	cpuTicks  uint64
	takenAt   time.Time
	exe       string
	knownName bool
}

// SuspectedMiners counts strong indicators from visible local procfs.
// Only the aggregate is returned. Process arguments and contents are never read.
func SuspectedMiners(ctx context.Context, hostRoot string) (int, error) {
	rootPath := filepath.Clean(hostRoot)
	if rootPath == "." {
		rootPath = "/"
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return 0, errors.New("local process metadata could not be opened")
	}
	defer root.Close()
	return observeMiners(ctx, root, time.Now, waitForMinerSample)
}

func observeMiners(ctx context.Context, root *os.Root, now func() time.Time, wait func(context.Context) error) (int, error) {
	proc, err := root.Open("proc")
	if err != nil {
		return 0, errors.New("local process list could not be read")
	}
	defer proc.Close()
	entries, err := proc.ReadDir(maxObservedProcesses + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, errors.New("local process list could not be read")
	}
	count, unreadable := 0, 0
	truncated := len(entries) > maxObservedProcesses
	candidates := make(map[int]miningSample)
	for _, entry := range entries[:min(len(entries), maxObservedProcesses)] {
		if err := ctx.Err(); err != nil {
			return count, err
		}
		pid, parseErr := strconv.Atoi(entry.Name())
		if parseErr != nil || pid < 1 || !entry.IsDir() {
			continue
		}
		sample, err := readMiningSample(root, pid, now)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			unreadable++
		}
		if sample.knownName {
			count++
		} else if sample.exe != "" {
			if len(candidates) >= maxCandidates {
				truncated = true
			} else {
				candidates[pid] = sample
			}
		}
	}

	// Require two consecutive high-CPU windows for an unknown binary. A
	// single short-lived startup burst is not evidence of sustained load.
	for round := 0; round < 2 && len(candidates) > 0; round++ {
		if err := wait(ctx); err != nil {
			return count, err
		}
		for pid, before := range candidates {
			if err := ctx.Err(); err != nil {
				return count, err
			}
			after, err := readMiningSample(root, pid, now)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				unreadable++
			}
			if !highMiningCPU(before, after) {
				delete(candidates, pid)
				continue
			}
			candidates[pid] = after
		}
	}
	count += len(candidates)
	if truncated || unreadable > 0 {
		return count, fmt.Errorf("local process coverage is incomplete (unreadable samples: %d, observation limit reached: %t)", unreadable, truncated)
	}
	return count, nil
}

func readMiningSample(root *os.Root, pid int, now func() time.Time) (miningSample, error) {
	prefix := "proc/" + strconv.Itoa(pid)
	data, err := readRootFileLimit(root, prefix+"/stat", 64<<10)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return missingMiningMetadata(root, prefix)
		}
		return miningSample{}, err
	}
	raw := string(data)
	start, ok := ParseStartTime(raw)
	open, close := strings.IndexByte(raw, '('), strings.LastIndex(raw, ") ")
	if !ok || open < 0 || close <= open {
		return miningSample{}, errors.New("invalid process stat")
	}
	fields := strings.Fields(raw[close+2:])
	flags, flagErr := strconv.ParseUint(fields[6], 10, 32)
	if flagErr != nil {
		return miningSample{}, errors.New("invalid process flags")
	}
	if fields[0] == "Z" || fields[0] == "X" || flags&procFlagKernelThread != 0 {
		return miningSample{}, nil
	}
	takenAt := now()
	known := knownMinerName(raw[open+1 : close])
	if known {
		return miningSample{knownName: true}, nil
	}
	exe, err := root.Readlink(prefix + "/exe")
	if errors.Is(err, fs.ErrNotExist) {
		return missingMiningMetadata(root, prefix)
	}
	if err != nil {
		return miningSample{}, err
	}
	if exe == "" || len(exe) > 4096 {
		return miningSample{}, errors.New("invalid process executable")
	}
	if knownMinerName(filepath.Base(strings.TrimSuffix(exe, " (deleted)"))) {
		return miningSample{knownName: true}, nil
	}
	if !transientMiningExecutable(exe) {
		return miningSample{}, nil
	}

	userTicks, userErr := strconv.ParseUint(fields[11], 10, 64)
	systemTicks, systemErr := strconv.ParseUint(fields[12], 10, 64)
	if userErr != nil || systemErr != nil || ^uint64(0)-userTicks < systemTicks {
		return miningSample{}, errors.New("invalid process CPU time")
	}
	return miningSample{startTime: start, cpuTicks: userTicks + systemTicks, takenAt: takenAt, exe: exe}, nil
}

func missingMiningMetadata(root *os.Root, prefix string) (miningSample, error) {
	// A procfs entry may disappear as we read it because the process exited.
	if _, err := root.Stat(prefix); errors.Is(err, fs.ErrNotExist) {
		return miningSample{}, fs.ErrNotExist
	}
	return miningSample{}, errors.New("running process metadata could not be read")
}

func highMiningCPU(before, after miningSample) bool {
	elapsed := after.takenAt.Sub(before.takenAt)
	return before.exe == after.exe && before.startTime == after.startTime &&
		elapsed > 0 && after.cpuTicks >= before.cpuTicks &&
		float64(after.cpuTicks-before.cpuTicks)/elapsed.Seconds() >= procTicksPerSecond*minerCPUFraction
}

func knownMinerName(s string) bool {
	switch strings.ToLower(s) {
	case "xmrig", "xmrig-notls", "xmr-stak", "minerd", "cpuminer", "cpuminer-opt", "cgminer", "bfgminer", "lolminer", "teamredminer", "nbminer", "phoenixminer":
		return true
	}
	return false
}

func transientMiningExecutable(exe string) bool {
	return strings.HasSuffix(exe, " (deleted)") || executableInTransientPath(exe)
}

func waitForMinerSample(ctx context.Context) error {
	timer := time.NewTimer(minerSampleInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
