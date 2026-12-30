// Command compare runs the same small requests against two workspaces and says
// how the answers differ. docs/compat/README.md describes it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const usage = `Usage:
  compare list
  compare record -name NAME -out FILE [-case CASE] [-may-use-this-account]
  compare diff FILE FILE

record reads COMPARE_URL and COMPARE_TOKEN from the environment.`

// errDifferent means that everything worked and the answers differ.
var errDifferent = errors.New("the answers differ")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout)
	stop()
	switch {
	case err == nil:
	case errors.Is(err, errDifferent):
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

func run(ctx context.Context, args []string, env func(string) string, out io.Writer) error {
	cases, err := loadCases()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "list":
		for _, c := range cases {
			fmt.Fprintf(out, "%-22s %s\n", c.Name, c.About)
		}
		return nil
	case "record":
		return record(ctx, args[1:], cases, env, out)
	case "diff":
		if len(args) != 3 {
			return errors.New(usage)
		}
		return diffFiles(args[1], args[2], out)
	}
	return errors.New(usage)
}

func record(ctx context.Context, args []string, cases []Case, env func(string) string, out io.Writer) error {
	flags := flag.NewFlagSet("record", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("name", "", "")
	file := flags.String("out", "", "")
	only := flags.String("case", "", "")
	mayUse := flags.Bool("may-use-this-account", false, "")
	if err := flags.Parse(args); err != nil || *name == "" || *file == "" || flags.NArg() > 0 {
		return errors.New(usage)
	}
	if *only != "" {
		var found []Case
		for _, c := range cases {
			if c.Name == *only {
				found = append(found, c)
			}
		}
		if found == nil {
			return fmt.Errorf("there is no case %q", *only)
		}
		cases = found
	}
	client, err := newClient(env("COMPARE_URL"), env("COMPARE_TOKEN"), *mayUse)
	if err != nil {
		return err
	}
	// Before any request, so that a wrong path doesn't waste a run.
	if _, err := os.Stat(filepath.Dir(*file)); err != nil {
		return err
	}
	recording, runErr := runCases(ctx, client, cases, out)
	if len(recording.Cases) == 0 {
		return runErr
	}
	recording.Target, recording.Date = *name, time.Now().UTC().Format(time.DateOnly)
	text, err := json.MarshalIndent(recording, "", "  ")
	if err != nil {
		return err
	}
	// The last safeguard: what is private never reaches the disk.
	if client.private.in(string(text)) {
		return errors.Join(runErr, errors.New("the recording held private data, so nothing was written"))
	}
	if err := os.WriteFile(*file, append(text, '\n'), 0o644); err != nil {
		return errors.Join(runErr, err)
	}
	fmt.Fprintf(out, "Wrote %s. Read it before you share it.\n", *file)
	return runErr
}
