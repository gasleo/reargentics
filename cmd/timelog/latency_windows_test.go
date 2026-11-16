package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Measures how long each logger takes per invocation and how much peak memory
// it uses, on temporary copies. It only runs with LATENCY=1:
//
//	LATENCY=1 go test -run Latency -v
func TestLatency(t *testing.T) {
	if os.Getenv("LATENCY") == "" {
		t.Skip("LATENCY=1 to measure")
	}
	h := newHarness(t)
	payload := []byte(`{"session_id":"f4a3efb0-4054-4652-9fe0-6e9ce2015be0","cwd":` + jstr(filepath.Dir(h.js)) +
		`,"hook_event_name":"UserPromptSubmit","prompt":"any question about the code"}`)
	const n = 30
	var nodeMs, goMs []float64
	var nodePeak, goPeak uintptr
	for i := 0; i < n; i++ { // interleaved, to spread the system noise
		d, peak := measure(t, exec.Command(h.node, h.js, "--event", "UserPromptSubmit"), payload)
		nodeMs, nodePeak = append(nodeMs, d), max(nodePeak, peak)
		d, peak = measure(t, exec.Command(h.bin, "--event", "UserPromptSubmit"), payload)
		goMs, goPeak = append(goMs, d), max(goPeak, peak)
	}
	report := func(name string, ms []float64, peak uintptr) {
		slices.Sort(ms)
		t.Logf("%-5s n=%d  min %6.1f ms  median %6.1f ms  p90 %6.1f ms  peak memory %5.1f MB",
			name, len(ms), ms[0], ms[len(ms)/2], ms[len(ms)*9/10], float64(peak)/(1<<20))
	}
	report("node", nodeMs, nodePeak)
	report("go", goMs, goPeak)
}

var procMemInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

// measure runs cmd end to end (spawn, stdin read, write, exit) and returns the
// milliseconds and the process's peak working set.
func measure(t *testing.T, cmd *exec.Cmd, stdin []byte) (float64, uintptr) {
	t.Helper()
	cmd.Stdin = bytes.NewReader(stdin)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Our own handle keeps the process object alive to query it after Wait.
	const processQueryLimitedInformation = 0x1000
	ph, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(ph)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	elapsed := float64(time.Since(start).Microseconds()) / 1000
	var pmc processMemoryCounters
	pmc.cb = uint32(unsafe.Sizeof(pmc))
	if r, _, err := procMemInfo.Call(uintptr(ph), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.cb)); r == 0 {
		t.Fatal(err)
	}
	return elapsed, pmc.peakWorkingSetSize
}
