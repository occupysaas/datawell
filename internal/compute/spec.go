package compute

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/occupysaas/datawell/internal/httpapi"
)

// The one version that DataWell has. deploy/engines/spark/Dockerfile decides it.
const (
	sparkVersion = "4.3.x-scala2.13"
	// Programs look for LTS in the name when they ask for a version with long support.
	// This is the only one, so they get it too.
	sparkName = "Spark 4.3, Scala 2.13, also for LTS"
)

type size struct {
	name     string
	memoryMB int
	cores    float64
}

// The runner decides what these mean.
var sizes = []size{{"small", 3 << 10, 2}, {"medium", 6 << 10, 4}, {"large", 12 << 10, 8}}

func bad(format string, a ...any) error {
	return httpapi.Fail(http.StatusBadRequest, fmt.Sprintf(format, a...))
}

// spec is what a request asks for, by field. A field that is empty is left out.
type spec map[string]json.RawMessage

func (s spec) clean() {
	maps.DeleteFunc(s, func(name string, v json.RawMessage) bool {
		if name == "autotermination_minutes" && string(v) == "0" {
			return false // never, which isn't the same as leaving it out
		}
		return slices.Contains([]string{"null", `""`, "{}", "[]", "false", "0"}, string(v))
	})
}

func field[T any](s spec, name string) (value T, err error) {
	if text, ok := s[name]; ok && json.Unmarshal(text, &value) != nil {
		err = bad("%s has the wrong type.", name)
	}
	return value, err
}

// ValidIdle says whether a cluster can stop after so many idle minutes. 0 means never.
func ValidIdle(minutes int) bool { return minutes == 0 || minutes >= 10 && minutes <= 43200 }

// wish is what a spec means here.
type wish struct {
	name, size, person string
	idle               *int // minutes, 0 for never, nil for the server's default
}

// One machine is asked for with these, by programs that were written before there
// was a field for it.
var singleNode = map[string]string{"spark.databricks.cluster.profile": "singleNode", "spark.master": "local[*]"}

// read checks a spec. Whatever DataWell can't do is refused, so that nobody
// believes that a setting works.
func (s spec) read() (w wish, err error) {
	s.clean()
	text := func(name string) (value string) {
		if err == nil {
			value, err = field[string](s, name)
		}
		return value
	}
	w.name, w.size, w.person = text("cluster_name"), text("node_type_id"), text("single_user_name")
	version, driver, mode, kind := text("spark_version"), text("driver_node_type_id"), text("data_security_mode"), text("kind")
	if err != nil {
		return w, err
	}
	for _, name := range []string{"spark_conf", "spark_env_vars"} {
		if strings.Contains(string(s[name]), "{{secrets/") {
			return w, bad("Secrets can't be used in %s, because everyone on the cluster could read them. Use dbutils.secrets.get in the code.", name)
		}
	}
	conf, err := field[map[string]string](s, "spark_conf")
	if err != nil {
		return w, err
	}
	tags, err := field[map[string]string](s, "custom_tags")
	if err != nil {
		return w, err
	}
	if _, err := field[bool](s, "is_single_node"); err != nil {
		return w, err
	}
	for _, name := range slices.Sorted(maps.Keys(s)) {
		switch name {
		case "cluster_name", "node_type_id", "single_user_name", "spark_version", "driver_node_type_id", "data_security_mode", "kind",
			"spark_conf", "custom_tags", "is_single_node":
		case "num_workers", "autoscale":
			return w, bad("DataWell runs a cluster on one machine. Leave out %s, or use 0 workers.", name)
		case "autotermination_minutes":
			minutes, err := field[int](s, name)
			if err != nil {
				return w, err
			}
			if !ValidIdle(minutes) {
				return w, bad("autotermination_minutes must be between 10 and 43200, or 0 for never.")
			}
			w.idle = &minutes
		default:
			return w, bad("DataWell doesn't support %s.", name)
		}
	}
	for key, value := range conf {
		if singleNode[key] != value {
			return w, bad("DataWell doesn't support the setting %s in spark_conf. A session can set its own.", key)
		}
	}
	if len(tags) > 50 {
		return w, bad("custom_tags can have 50 entries.")
	}
	if w.size == "" {
		w.size = driver
	}
	if w.size == "" {
		w.size = sizes[0].name
	}
	switch {
	case version != sparkVersion:
		return w, bad("spark_version must be %s.", sparkVersion)
	case !slices.ContainsFunc(sizes, func(z size) bool { return z.name == w.size }) || driver != "" && driver != w.size:
		return w, bad("node_type_id must be small, medium or large, and driver_node_type_id the same.")
	case mode != "" && !slices.Contains([]string{"SINGLE_USER", "DATA_SECURITY_MODE_DEDICATED", "DATA_SECURITY_MODE_AUTO"}, mode):
		return w, bad("A cluster in DataWell belongs to one person. Use SINGLE_USER as data_security_mode.")
	case kind != "" && kind != "CLASSIC_PREVIEW":
		return w, bad("DataWell doesn't support this kind.")
	case utf8.RuneCountInString(w.name) > 100 || strings.ContainsAny(w.name, "\r\n\x00"):
		return w, bad("cluster_name can have 100 characters, on one line.")
	}
	return w, nil
}

// ForRun checks the cluster that a job asks for its runs, and returns its size. It belongs
// to the job's account and goes with the run, so it can't say otherwise. Empty fields are
// taken out of asked, because what the job keeps has only what was checked.
func ForRun(asked map[string]any) (size string, err error) {
	s := spec{}
	for name, value := range asked {
		if s[name], err = json.Marshal(value); err != nil {
			return "", err
		}
	}
	w, err := s.read()
	switch {
	case err != nil:
		return "", err
	case w.person != "":
		return "", bad("The cluster of a run belongs to the job's account. Leave out single_user_name.")
	case w.idle != nil:
		return "", bad("The cluster of a run ends with it. Leave out autotermination_minutes.")
	}
	maps.DeleteFunc(asked, func(name string, _ any) bool { _, kept := s[name]; return !kept })
	return w.size, nil
}
