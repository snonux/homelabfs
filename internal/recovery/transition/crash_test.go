package transition

import (
	"context"
	"errors"
	"os"
	"testing"
)

// TestCrashAtEveryFailpointResumesSameAttempt crashes the controller's disk
// at each of the 104 controller failpoints, reloads the log under a new
// controller launch and runs to SERVING. The resumed controller must keep the
// recovery ID and never perform a side effect whose COMPLETE was durable.
func TestCrashAtEveryFailpointResumesSameAttempt(t *testing.T) {
	points := ControllerPoints()
	if len(points) != 104 {
		t.Fatalf("%d failpoints, want 104", len(points))
	}
	for _, p := range points {
		t.Run(p, func(t *testing.T) {
			w := newWorld(t)
			w.fail = p
			c := w.begin(TriggerSequencer)
			if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
				t.Fatalf("failpoint not reached: %v", err)
			}
			c = w.crash()
			s, err := c.Run(context.Background())
			if err != nil || c.Result() != Finished || s.State != "SERVING" {
				t.Fatalf("resume: %v %v %+v", err, c.Result(), s)
			}
			if len(w.fake.attempts) != 1 || !w.fake.attempts[testAttempt] {
				t.Fatalf("recovery IDs used: %v", w.fake.attempts)
			}
			// No key performed more than twice: once before the crash, at
			// most one identical resend after it.
			for k, n := range w.fake.performs {
				if n > 2 {
					t.Fatalf("key %v performed %d times", k, n)
				}
			}
			// A second crash after FINISHED stays finished.
			c = w.crash()
			before := len(w.fake.order)
			if _, err := c.Run(context.Background()); err != nil || c.Result() != Finished || len(w.fake.order) != before {
				t.Fatal("finished attempt acted after restart")
			}
		})
	}
}

func TestLoadFailsClosedOnDamagedLog(t *testing.T) {
	ctx := context.Background()
	dir := "transition-v1/" + testCluster.String() + "/attempts/" + testAttempt.String()
	for name, damage := range map[string]func(w *world){
		"foreign file": func(w *world) {
			f, _ := w.disk.Open(ctx, dir+"/junk", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			_ = f.Close()
		},
		"hole": func(w *world) {
			f, _ := w.disk.Open(ctx, dir+"/r00000000000000000009.hfsntrx", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			_ = f.Close()
		},
		"bad mode": func(w *world) {
			f, _ := w.disk.Open(ctx, dir+"/r00000000000000000002.hfsntrx", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			_ = f.Close()
		},
		"torn record": func(w *world) {
			f, _ := w.disk.Open(ctx, dir+"/r00000000000000000002.hfsntrx", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			_, _ = f.WriteAt(ctx, []byte("HFSNTRX"), 0)
			_ = f.Close()
		},
	} {
		w := newWorld(t)
		if _, err := w.store.Create(ctx, testAttempt, launch1, testHeader(TriggerSequencer)); err != nil {
			t.Fatal(err)
		}
		damage(w)
		if _, err := w.store.Load(ctx, testAttempt, launch2); err == nil {
			t.Errorf("%s: damaged log loaded", name)
		}
	}
}

func TestStepLogFullNeedsOperator(t *testing.T) {
	old := recordCap
	recordCap = 6
	defer func() { recordCap = old }()
	w := newWorld(t)
	c := w.begin(TriggerSequencer)
	s, err := c.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.WaitReason != "step-log-full" || !s.OperatorNeeded || len(c.cfg.Log.Records()) != 6 {
		t.Fatalf("status %+v, %d records", s, len(c.cfg.Log.Records()))
	}
}

func TestRecordedEvidenceIsReverifiedOnResume(t *testing.T) {
	w := newWorld(t)
	w.fail = "L2.after-complete"
	c := w.begin(TriggerSequencer)
	if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	c = w.crash()
	w.fake.verifyBad["S3"] = true
	s, err := c.Run(context.Background())
	if err != nil || s.Transition.Hold != "QUARANTINED" || s.WaitReason != "quarantined:evidence:S3" || s.Transition.Step != "S3" {
		t.Fatalf("%v %+v", err, s)
	}
	if w.fake.performs[key{attempt: testAttempt, code: 81}] != 0 {
		t.Fatal("controller continued past unverifiable recorded evidence")
	}
}
