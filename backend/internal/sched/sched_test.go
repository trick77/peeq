package sched

import (
	"testing"
	"time"
)

// rand is a replaceable seam: a jitter wider than the base must clamp to the
// floor, never turn a weekly schedule into a tight loop hammering YouTube.
func TestJitteredInterval(t *testing.T) {
	const base, jitter = 24 * time.Hour, 3 * time.Hour
	for _, r := range []float64{0, 0.5, 0.999} {
		got := JitteredInterval(base, jitter, time.Hour, func() float64 { return r })
		if got < base-jitter || got >= base+jitter {
			t.Fatalf("rand=%v gave %v, outside [%v, %v)", r, got, base-jitter, base+jitter)
		}
	}
	if got := JitteredInterval(2*time.Hour, 10*time.Hour, time.Hour, func() float64 { return 0 }); got != time.Hour {
		t.Fatalf("got %v, want the %v floor", got, time.Hour)
	}
}

func TestSlot_spacesMembersEvenlyAcrossThePeriod(t *testing.T) {
	const period, count = 24 * time.Hour, 44
	var prev time.Duration
	for rank := 0; rank < count; rank++ {
		got := Slot(rank, count, period)
		if got < 0 || got >= period {
			t.Fatalf("rank %d gave slot %v, outside [0, %v)", rank, got, period)
		}
		if rank > 0 {
			if gap := got - prev; gap < period/count-time.Second || gap > period/count+time.Second {
				t.Fatalf("rank %d sits %v after its neighbour, want ~%v", rank, gap, period/count)
			}
		}
		prev = got
	}
}

// A count of zero has no cycle to divide, and dividing by it would panic in
// the middle of a reschedule: the one place a schedule must never fail.
func TestSlot_degenerateMembership(t *testing.T) {
	for _, c := range []struct{ rank, count int }{{0, 0}, {3, 0}, {-1, 4}} {
		if got := Slot(c.rank, c.count, 24*time.Hour); got != 0 {
			t.Fatalf("Slot(%d, %d) = %v, want 0", c.rank, c.count, got)
		}
	}
	if got, want := Slot(5, 4, 24*time.Hour), Slot(1, 4, 24*time.Hour); got != want {
		t.Fatalf("Slot(5, 4) = %v, want it to wrap onto Slot(1, 4) = %v", got, want)
	}
}

// An anchor exactly on a slot moves a whole period (what makes a skip a skip).
// The 1960 anchor guards the double modulo: Go's % is negative for a negative
// operand, which would put the answer a period in the past.
func TestNextSlotAfter_landsOnTheSlot(t *testing.T) {
	const period, slot = 24 * time.Hour, 9 * time.Hour
	for _, anchor := range []time.Time{
		time.Date(2026, 7, 22, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 22, 9, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 22, 23, 59, 59, 0, time.UTC),
		time.Date(1960, 3, 4, 15, 0, 0, 0, time.UTC),
	} {
		got := NextSlotAfter(anchor, period, slot)
		if !got.After(anchor) || got.Sub(anchor) > period {
			t.Fatalf("anchor %v gave %v, want the next slot within one period", anchor, got)
		}
		if off := ((time.Duration(got.UnixNano()) % period) + period) % period; off != slot {
			t.Fatalf("anchor %v landed %v into the cycle, want %v", anchor, off, slot)
		}
	}
}
