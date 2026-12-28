package orchestration

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestFreeRAMIsMeasured(t *testing.T) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		t.Skip(err)
	}
	percent, err := unix.SysctlUint32("kern.memorystatus_level")
	if err != nil {
		t.Skip(err)
	}
	got, want := (OSResourceSampler{}).Sample().AvailRAMMB, int64(total>>20)*int64(percent)/100
	// It moves a little between the two reads.
	if diff := got - want; got <= 0 || max(diff, -diff) > int64(total>>20)/10 {
		t.Fatalf("free RAM %d MB, the kernel says %d MB", got, want)
	}
}
