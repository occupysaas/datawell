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

// sampleTables are in the order of the statements: one makes the table, the next fills it.
var sampleTables = []struct{ name, columns string }{
	{"products", "product_id name category price"},
	{"customers", "customer_id name city joined"},
	{"orders", "order_id customer_id product_id quantity ordered_at note"},
}

const (
	catalogAPI    = "/api/2.1/unity-catalog/"
	sampleComment = "A made-up bike shop, to try things out"
	// The schema's comment until all of it is there.
	sampleUnfinished = sampleComment + " (not finished)"
)

// fill makes what is missing, so it goes on where an earlier try stopped. It deletes nothing.
func (s sampler) fill(ctx context.Context) error {
	ctx, stop := context.WithTimeout(ctx, 20*time.Minute)
	defer stop()
	var schema struct {
		Comment string `json:"comment"`
	}
	there, err := s.ask(ctx, http.MethodGet, catalogAPI+"schemas/"+sampleSchema, nil, &schema)
	if err != nil {
		return err
	}
	if there {
		switch schema.Comment {
		case sampleComment:
			_, err := fmt.Fprintf(s.out, "The sample data is there already, in %s.\n", sampleSchema)
			return err
		case sampleUnfinished:
		default:
			_, err := fmt.Fprintf(s.out, "There is another %s already, so no sample data was added.\n", sampleSchema)
			return err
		}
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
	warehouse := list.Warehouses[0].ID
	_, _ = fmt.Fprintln(s.out, "Making the tables of a bike shop. The first time, this takes a minute or two.")
	statements := strings.Split(strings.TrimSuffix(strings.TrimSpace(sampleSQL), "\n;"), "\n;\n")
	if !there {
		if _, err := s.run(ctx, warehouse, statements[0]); err != nil {
			return err
		}
	}
	// Everyone may use the catalog main already.
	if err := s.share(ctx, "schema/"+sampleSchema, "USE_SCHEMA"); err != nil {
		return err
	}
	for i, t := range sampleTables {
		table := sampleSchema + "." + t.name
		var is struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
		}
		there, err := s.ask(ctx, http.MethodGet, catalogAPI+"tables/"+table, nil, &is)
		if err != nil {
			return err
		}
		if !there {
			if _, err := s.run(ctx, warehouse, statements[2*i+1]); err != nil {
				return err
			}
		} else {
			var columns []string
			for _, c := range is.Columns {
				columns = append(columns, c.Name)
			}
			if strings.Join(columns, " ") != t.columns { // someone else's, so never share it
				return fmt.Errorf("%s isn't the sample table. Rename or delete it, then try again", table)
			}
		}
		rows, err := s.run(ctx, warehouse, "SELECT count(*) FROM "+table)
		if err != nil {
			return err
		}
		if len(rows) == 1 && len(rows[0]) == 1 && rows[0][0] == "0" {
			if _, err := s.run(ctx, warehouse, statements[2*i+2]); err != nil {
				return err
			}
		}
		// Each one by itself: a right on the schema would count for later tables too.
		if err := s.share(ctx, "table/"+table, "SELECT"); err != nil {
			return err
		}
	}
	// From now on the tables and who may read them are left alone.
	if _, err := s.ask(ctx, http.MethodPatch, catalogAPI+"schemas/"+sampleSchema, map[string]string{"comment": sampleComment}, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintf(s.out, "Done. Everyone can read the tables in %s.\n", sampleSchema)
	return err
}

func (s sampler) share(ctx context.Context, on, right string) error {
	change := map[string]any{"changes": []any{map[string]any{"principal": "users", "add": []string{right}}}}
	found, err := s.ask(ctx, http.MethodPatch, catalogAPI+"permissions/"+on, change, nil)
	if err == nil && !found {
		err = fmt.Errorf("%s can't be shared, because it isn't there", on)
	}
	return err
}

// run waits until a statement has ended, and returns its rows.
func (s sampler) run(ctx context.Context, warehouse, statement string) ([][]string, error) {
	var answer struct {
		ID     string `json:"statement_id"`
		Status struct {
			State string `json:"state"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"status"`
		Result struct {
			Rows [][]string `json:"data_array"`
		} `json:"result"`
	}
	if _, err := s.ask(ctx, http.MethodPost, "/api/2.0/sql/statements", map[string]string{"statement": statement, "warehouse_id": warehouse, "wait_timeout": "30s"}, &answer); err != nil {
		return nil, err
	}
	for answer.Status.State == "PENDING" || answer.Status.State == "RUNNING" {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
		found, err := s.ask(ctx, http.MethodGet, "/api/2.0/sql/statements/"+answer.ID, nil, &answer)
		if err == nil && !found {
			err = errors.New("a statement is gone")
		}
		if err != nil {
			return nil, err
		}
	}
	if answer.Status.State != "SUCCEEDED" {
		first, _, _ := strings.Cut(statement, "\n")
		return nil, fmt.Errorf("%q ended as %q: %s", first, answer.Status.State, answer.Status.Error.Message)
	}
	return answer.Result.Rows, nil
}
