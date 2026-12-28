package orchestration

import "testing"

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
