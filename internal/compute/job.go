package compute

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// JobCluster waits for the environment of a run, or for the existing cluster that a step
// names. Steps that start together get the same one. If a step before this one broke the
// environment, for example because it needed too much memory, there is a new one.
func (s *Service) JobCluster(ctx context.Context, person, run int64, holder, existing, size string) (string, error) {
	if err := s.ready(); err != nil {
		return "", err
	}
	var before int
	if existing == "" {
		if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM clusters WHERE job_run = $1", run).Scan(&before); err != nil {
			return "", err
		}
	}
	id, err := s.jobCluster(ctx, person, run, holder, existing, size)
	var refused *httpapi.Error
	gone := errors.Is(err, ErrStopped) || errors.As(err, &refused) && (refused.Code == "INVALID_STATE" || refused.Status == http.StatusNotFound)
	if before > 0 && id != "" && gone {
		if err := s.endJob(ctx, person, id); err != nil {
			return "", err
		}
		id, err = s.jobCluster(ctx, person, run, holder, existing, size)
	}
	if errors.As(err, &refused) {
		said := *refused
		said.Message = strings.Replace(said.Message, "The warehouse", "The cluster", 1)
		err = &said
	}
	return id, err
}

func (s *Service) jobCluster(ctx context.Context, person, run int64, holder, existing, size string) (string, error) {
	id := existing
	if id == "" {
		if err := MayCreate(ctx, s.DB, person); err != nil {
			return "", err
		}
		err := s.DB.QueryRow(ctx, `INSERT INTO clusters(cluster_id,name,spec,size,person,creator,wanted,waiting_since,idle_minutes,job_run)
 SELECT $1,'Job','{}',$2,$3,$3,true,now(),0,id FROM job_runs WHERE id=$4 AND holder=$5 AND NOT cancelled FOR SHARE
 ON CONFLICT(job_run) DO UPDATE SET job_run=excluded.job_run RETURNING cluster_id`, strings.ToLower(rand.Text()), size, person, run, holder).Scan(&id)
		if err != nil {
			return "", err
		}
		if err = promptly(ctx, func() error { return s.admit(ctx, environment(id, 1)) }); err != nil {
			return "", err
		}
	} else {
		if err := MayRunCode(ctx, s.DB, person, id); err != nil {
			return "", err
		}
		var wanted bool
		if err := s.DB.QueryRow(ctx, "SELECT wanted FROM clusters WHERE cluster_id=$1", id).Scan(&wanted); err != nil {
			return "", err
		}
		if !wanted {
			err := promptly(ctx, func() error { return s.run(ctx, auth.User{ID: person}, id, false) })
			var e *httpapi.Error
			if err != nil && (!errors.As(err, &e) || e.Code != "INVALID_STATE") {
				return "", err
			}
		}
	}
	var stops int
	if err := s.DB.QueryRow(ctx, "SELECT stops FROM clusters WHERE cluster_id=$1", id).Scan(&stops); err != nil {
		return "", err
	}
	return id, s.wait(ctx, id, stops)
}

// promptly doesn't wait for do any longer once ctx is over. What do began goes on, and the
// lock of the cluster keeps it apart from what ends the cluster.
func promptly(ctx context.Context, do func() error) error {
	done := make(chan error, 1)
	go func() { done <- do() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// EndJob waits for the runner before forgetting the old cluster.
func (s *Service) EndJob(ctx context.Context, run int64, holder string) error {
	var id string
	var person int64
	err := s.DB.QueryRow(ctx, `SELECT cluster_id,person FROM clusters WHERE job_run=$1 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2)`, run, holder).Scan(&id, &person)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = s.ready(); err != nil {
		return err
	}
	return s.endJob(ctx, person, id)
}

func (s *Service) endJob(ctx context.Context, person int64, id string) error {
	if err := s.Close(ctx, person, []string{id}); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, "DELETE FROM clusters WHERE cluster_id=$1 AND job_run IS NOT NULL", id)
	return err
}
