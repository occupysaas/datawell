package jobs

import (
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// How long runs stay, which administrators choose. Tidy deletes them.

var adminOnly = httpapi.Fail(http.StatusForbidden, "Only an administrator can do this.")

func (s *Service) showKept(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	var out api.JobSettings
	if err := s.DB.QueryRow(r.Context(), "SELECT keep_days FROM job_settings").Scan(&out.KeepDays); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) keep(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	in, err := httpapi.Read[api.JobSettingsChange](w, r)
	if err != nil {
		return err
	}
	if in.KeepDays < 7 || in.KeepDays > 365 {
		return httpapi.Invalid(map[string]string{"keepDays": "Enter a number from 7 to 365."})
	}
	ctx := r.Context()
	if err := s.Auth.Administer(ctx, u, func(tx pgx.Tx) error {
		// Only from what the person saw, because fewer days delete runs for good.
		done, err := tx.Exec(ctx, "UPDATE job_settings SET keep_days=$1 WHERE keep_days=$2", in.KeepDays, in.Before)
		if err == nil && done.RowsAffected() == 0 {
			return httpapi.Fail(http.StatusConflict, "Somebody else changed these settings. Read them again first.")
		}
		return err
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
