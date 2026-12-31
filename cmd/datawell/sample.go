package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/occupysaas/datawell/internal/auth"
)

// sampleSQL makes the tables of a made-up bike shop. Statements end with a line ";".
//
//go:embed sample.sql
var sampleSQL string

const sampleSchema = "main.bike_shop"

// addSampleData fills a schema with made-up tables, as an administrator and through the
// API of the running server. So it needs everything that running SQL needs.
func addSampleData(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("add-sample-data", flag.ContinueOnError)
	email := flags.String("email", "", "email address of the administrator who will own the tables")
	if err := flags.Parse(args); err != nil {
		return err
	}
	db, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	token, forget, err := auth.ShortToken(ctx, db, *email, "Sample data", time.Hour)
	if err != nil {
		return err
	}
	defer forget()
	address := os.Getenv("DATAWELL_ADDR")
	if address == "" {
		address = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("DATAWELL_ADDR: %w", err)
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return sampler{"http://" + net.JoinHostPort(host, port), token, out}.fill(ctx)
}

type sampler struct {
	site, token string
	out         io.Writer
}

// ask sends a request and reads the answer. A refusal is an error, except for 404.
func (s sampler) ask(ctx context.Context, method, path string, body, into any) (found bool, err error) {
	var sent bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&sent).Encode(body); err != nil {
			return false, err
		}
	}
	ctx, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, method, s.site+path, &sent)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("DataWell doesn't answer. Is it running? %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return false, err
	}
	if res.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if res.StatusCode != http.StatusOK {
		var said struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &said)
		return false, fmt.Errorf("%s gave %d: %s", path, res.StatusCode, said.Message)
	}
	if into != nil {
		err = json.Unmarshal(data, into)
	}
	return true, err
}

func (s sampler) fill(ctx context.Context) error {
	schema := "/api/2.1/unity-catalog/schemas/" + url.PathEscape(sampleSchema)
	there, err := s.ask(ctx, http.MethodGet, schema, nil, nil)
	if err != nil {
		return err
	}
	if there {
		_, err := fmt.Fprintf(s.out, "The sample data is there already, in %s.\n", sampleSchema)
		return err
	}
	var list struct {
		Warehouses []struct {
			ID string `json:"id"`
		} `json:"warehouses"`
	}
	if _, err := s.ask(ctx, http.MethodGet, "/api/2.0/sql/warehouses", nil, &list); err != nil {
		return err
	}
	if len(list.Warehouses) == 0 {
		return errors.New("there is no SQL warehouse")
	}
	_, _ = fmt.Fprintln(s.out, "Making the tables of a bike shop. The first time, this takes a minute or two.")
	warehouse := list.Warehouses[0].ID
	statements := strings.Split(strings.TrimSuffix(strings.TrimSpace(sampleSQL), "\n;"), "\n;\n")
	if err := s.run(ctx, warehouse, statements[0]); err != nil {
		return err
	}
	if err := s.tables(ctx, warehouse, statements[1:]); err != nil {
		// So that it can be tried again.
		if undo := s.run(context.WithoutCancel(ctx), warehouse, "DROP SCHEMA "+sampleSchema+" CASCADE"); undo != nil {
			err = fmt.Errorf("%w. Delete %s before you try again: %w", err, sampleSchema, undo)
		}
		return err
	}
	_, err = fmt.Fprintf(s.out, "Done. Everyone can read %s.\n", sampleSchema)
	return err
}

// tables fills the new schema and lets everyone read it.
func (s sampler) tables(ctx context.Context, warehouse string, statements []string) error {
	for _, statement := range statements {
		if err := s.run(ctx, warehouse, statement); err != nil {
			return err
		}
	}
	for _, g := range []struct {
		on     string
		rights []string
	}{{"schema/" + sampleSchema, []string{"USE_SCHEMA", "SELECT"}}, {"catalog/main", []string{"USE_CATALOG"}}} {
		change := map[string]any{"changes": []any{map[string]any{"principal": "users", "add": g.rights}}}
		found, err := s.ask(ctx, http.MethodPatch, "/api/2.1/unity-catalog/permissions/"+g.on, change, nil)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%s can't be shared, because it isn't there", g.on)
		}
	}
	return nil
}

// run waits until a statement has ended.
func (s sampler) run(ctx context.Context, warehouse, statement string) error {
	var answer struct {
		ID     string `json:"statement_id"`
		Status struct {
			State string `json:"state"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"status"`
	}
	if _, err := s.ask(ctx, http.MethodPost, "/api/2.0/sql/statements", map[string]string{"statement": statement, "warehouse_id": warehouse, "wait_timeout": "30s"}, &answer); err != nil {
		return err
	}
	for answer.Status.State == "PENDING" || answer.Status.State == "RUNNING" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		if _, err := s.ask(ctx, http.MethodGet, "/api/2.0/sql/statements/"+answer.ID, nil, &answer); err != nil {
			return err
		}
	}
	if answer.Status.State != "SUCCEEDED" {
		first, _, _ := strings.Cut(statement, "\n")
		return fmt.Errorf("%q ended as %q: %s", first, answer.Status.State, answer.Status.Error.Message)
	}
	return nil
}
