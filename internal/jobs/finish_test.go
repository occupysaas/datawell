package jobs

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

func TestFinishOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.New(t)
	account, err := auth.AddUser(ctx, db, auth.User{Email: "mei@example.com", DisplayName: "Mei"}, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	e := &emails{OnFailure: []string{"team@example.com"}, OnLate: []string{"late@example.com"}}
	h := &health{Rules: []rule{{Metric: "RUN_DURATION_SECONDS", Op: "GREATER_THAN", Value: 60}}}
	config := settings{EmailNotifications: e, Health: h, Tasks: []task{{Key: "load", EmailNotifications: e, Health: h}}}
	var run, step int64
	if err := db.QueryRow(ctx, `WITH j AS (
 INSERT INTO jobs(name,settings,run_as,creator) VALUES ('load',$1,$2,$2) RETURNING job_id)
 INSERT INTO job_runs(job_id,account,inputs,phase,holder,started) SELECT job_id,$2,'{}','RUNNING','current',now()-interval '2 minutes' FROM j RETURNING id`, text(config), account).Scan(&run); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO job_steps(run_id,key,object_id,version,language,content,phase,started)
 VALUES ($1,'load','1',1,'PYTHON','','RUNNING',now()-interval '2 minutes') RETURNING id`, run).Scan(&step); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{step, 0} {
		key := ""
		if id == step {
			key = "load"
		}
		for i, holder := range []string{"lost", "current", "current"} {
			if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return finish(ctx, tx, run, holder, id, "FAILED", "private") }); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE run_id=$1 AND step=$2", run, key).Scan(&count); err != nil || count != 2*min(i, 1) { // that it failed, and that it took long, which nobody had seen yet
				t.Fatalf("step %d, holder %s: %d messages, %v", id, holder, count, err)
			}
		}
	}
}
