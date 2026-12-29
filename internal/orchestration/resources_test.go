package orchestration

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A linked laptop does its work itself, so its steps take no slot here and do
// not wait for this computer. The limit of the project still counts them.
func TestStepsOnALinkedLaptopTakeNoSlotHere(t *testing.T) {
	adm := NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.99, AvailRAMMB: 8192, CPUs: 4}})
	adm.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 1, MaxScopeConcurrent: 2})
	for _, c := range []struct {
		key, device string
		ok          bool
	}{{"here", "", false}, {"there-1", "laptop", true}, {"there-2", "laptop", true}, {"there-3", "laptop", false}} {
		if ok, why := adm.TryAdmit(AdmissionLease{Key: c.key, ScopeKey: "p", Device: c.device}); ok != c.ok {
			t.Errorf("%s: %v %s", c.key, ok, why)
		}
	}
	if n := adm.usedOn("laptop"); n != 2 {
		t.Errorf("%d steps on the laptop", n)
	}
	adm.Release("there-1")
	if ok, why := adm.TryAdmit(AdmissionLease{Key: "there-3", ScopeKey: "p", Device: "laptop"}); !ok {
		t.Error(why)
	}
}

// A pause ends below the low mark, not between the marks, and running steps go
// on. A pause that the load average caused ends with the first measurement.
func TestCPUPressureHasTwoMarks(t *testing.T) {
	at := &testSampler{snap: ResourceSnapshot{CPUs: 8, AvailRAMMB: 8192}}
	adm := NewResourceAdmission(at)
	adm.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 50, MaxScopeConcurrent: 50, CPUHighWatermark: 0.8, CPULowWatermark: 0.6})
	running := 0
	for i, c := range []struct {
		cpu      float64
		measured bool
		ram      int64
		admit    bool
	}{
		{0.3, true, 8192, true}, {0.79, true, 8192, true}, {0.8, true, 8192, false}, {0.7, true, 8192, false}, {0.6, true, 8192, true},
		{3, false, 8192, false}, {0.7, false, 8192, false}, {0.7, true, 8192, true}, // the guess is over
		{0.1, true, 300, false}, {0.1, true, 8192, true}, // RAM counts by itself
		{3, false, 8192, false}, {0.9, true, 8192, false}, {0.7, true, 300, false}, {0.2, true, 8192, true},
	} {
		at.mu.Lock()
		at.snap.CPULoadRatio, at.snap.CPUMeasured, at.snap.AvailRAMMB = c.cpu, c.measured, c.ram
		at.mu.Unlock()
		ok, why := adm.TryAdmit(AdmissionLease{Key: string(rune('a' + i)), ScopeKey: "p"})
		if ok != c.admit {
			t.Fatalf("sample %d, %+v: %v %s", i, c, ok, why)
		}
		if ok {
			running++
		}
		if n, _ := adm.ActiveCounts("p"); n != running {
			t.Fatalf("sample %d: %d steps run, want %d", i, n, running)
		}
	}
}

// The scheduler never waits for a measurement. A failed or old one gives way to
// the load average.
func TestCPUMeterNeverBlocks(t *testing.T) {
	step, answer := make(chan struct{}), make(chan error)
	m := &cpuMeter{measure: func(context.Context) (float64, error) {
		step <- struct{}{}
		return 0.4, <-answer
	}}
	idle := func() {
		for {
			m.mu.Lock()
			busy := m.running
			m.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	if _, ok := m.latest(time.Now()); ok {
		t.Fatal("a value without a measurement")
	}
	<-step
	m.latest(time.Now()) // One measurement at a time: a second one would block on step.
	answer <- errors.New("no iostat")
	idle()
	if _, ok := m.latest(time.Now()); ok {
		t.Fatal("a failed measurement counts")
	}
	<-step
	answer <- nil
	idle()
	if share, ok := m.latest(time.Now()); !ok || share != 0.4 {
		t.Fatalf("%v %v", share, ok)
	}
	<-step
	if _, ok := m.latest(time.Now().Add(cpuFresh)); ok {
		t.Fatal("an old measurement counts")
	}
	answer <- nil
}
