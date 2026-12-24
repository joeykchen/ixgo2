package vm

import "testing"

func TestRunQueueBudget(t *testing.T) {
	var q RunQueue[int]
	q.Add(1)
	q.Add(2)
	atomic := true
	inAtomic := func(id int) bool { return id == 1 && atomic }
	for left := quantum; left > 0; left -= 7 {
		id, n := q.Next(7, inAtomic)
		if id != 1 || n != min(7, left) {
			t.Fatalf("budget %d: task %d, limit %d", left, id, n)
		}
		if q.Charge(n, false) || q.remaining != left-n {
			t.Fatal("lost partial quantum")
		}
	}
	if id, n := q.Next(100, inAtomic); id != 1 || n != 1 {
		t.Fatalf("atomic extension: task %d, limit %d", id, n)
	}
	q.Charge(1, false)
	atomic = false
	if id, n := q.Next(100, inAtomic); id != 2 || n != quantum {
		t.Fatalf("next task %d, limit %d", id, n)
	}
}

func TestRunQueueYield(t *testing.T) {
	var q RunQueue[int]
	q.Add(1)
	q.Add(2)
	q.Yield()
	q.Charge(3, false)
	atomic := true
	inAtomic := func(int) bool { return atomic }
	if id, n := q.Next(100, inAtomic); id != 1 || n != 1 {
		t.Fatalf("yield interrupted atomic task: task %d, limit %d", id, n)
	}
	q.Charge(1, false)
	atomic = false
	if id, n := q.Next(100, inAtomic); id != 2 || n != quantum {
		t.Fatalf("yield charged next task: task %d, limit %d", id, n)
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
	for _, used := range []int{3, quantum} {
		var q RunQueue[string]
		q.Add("root")
		q.Add("worker")
		q.Add("callback")
		q.Preempt()
		q.Charge(used, false)
		atomic := true
		inAtomic := func(id string) bool { return id == "root" && atomic }
		if id, n := q.Next(100, inAtomic); id != "root" || n != 1 {
			t.Fatalf("after %d instructions: interrupted atomic update with %q, limit %d", used, id, n)
		}
		q.Charge(1, false)
		atomic = false
		if id, n := q.Next(100, inAtomic); id != "callback" || n != quantum {
			t.Fatalf("after %d instructions: preempted by %q, limit %d", used, id, n)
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
}
