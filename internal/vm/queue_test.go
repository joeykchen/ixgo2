package vm

import "testing"

func TestRunQueueBudget(t *testing.T) {
	var q RunQueue[int]
	q.Add(1)
	q.Add(2)
	for left := quantum; left > 0; left -= 7 {
		id, n := q.Next(7)
		if id != 1 || n != min(7, left) {
			t.Fatalf("budget %d: task %d, limit %d", left, id, n)
		}
		if q.Charge(n, false) || q.Expired() != (n == left) {
			t.Fatal("lost partial quantum")
		}
	}
	q.Rotate(true)
	if id, n := q.Next(100); id != 1 || n != 1 {
		t.Fatalf("atomic extension: task %d, limit %d", id, n)
	}
	q.Charge(1, false)
	q.Rotate(false)
	if id, n := q.Next(100); id != 2 || n != quantum {
		t.Fatalf("next task %d, limit %d", id, n)
	}
}

func TestRunQueueBlockedPass(t *testing.T) {
	var q RunQueue[int]
	q.Add(1)
	q.Add(2)
	if q.Charge(1, true) || q.Charge(2, true) {
		t.Fatal("work before a block must restart the pass")
	}
	q.Progress()
	for range 2 {
		if q.Charge(1, true) || !q.Charge(1, true) {
			t.Fatal("expected a full blocked pass")
		}
	}
	if q.Charge(1, true) || q.Charge(1, false) || q.Charge(1, true) {
		t.Fatal("runnable task counted as blocked")
	}
}

func TestRunQueuePreemption(t *testing.T) {
	var q RunQueue[string]
	q.Add("root")
	q.Add("worker")
	q.Add("callback")
	q.Preempt()
	q.Charge(3, false)
	if id, n := q.Next(100); id != "callback" || n != quantum {
		t.Fatalf("preempted by %q, limit %d", id, n)
	}
	for _, want := range []string{"callback", "root", "worker"} {
		if got := q.Remove(); got != want {
			t.Fatalf("removed %q, want %q", got, want)
		}
	}
	if len(q.Tasks()) != 0 {
		t.Fatal("completed tasks retained")
	}
}
