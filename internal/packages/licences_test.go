package packages

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLicences(t *testing.T) {
	for stated, want := range map[string]Kind{
		"License-Expression: MIT": Open,
		"License-Expression: mit": Open,
		"License-Expression: BSD-3-Clause AND 0BSD AND MIT AND Zlib AND CC0-1.0":               Open,
		"License-Expression: MPL-2.0":                                                          Shared,
		"License-Expression: LGPL-3.0-or-later":                                                Shared,
		"License-Expression: GPL-3.0-only":                                                     Copyleft,
		"License-Expression: GPL-2.0+":                                                         Copyleft,
		"License-Expression: AGPL-3.0-or-later":                                                Copyleft,
		"License-Expression: MIT OR GPL-3.0-only":                                              Open,
		"License-Expression: MIT AND GPL-3.0-only":                                             Copyleft,
		"License-Expression: MIT AND (Apache-2.0 OR GPL-2.0-only)":                             Open,
		"License-Expression: MIT OR Apache-2.0 AND GPL-2.0-only":                               Open,
		"License-Expression: (MIT OR Apache-2.0) AND GPL-2.0-only":                             Copyleft,
		"License-Expression: GPL-3.0-or-later WITH GCC-exception-3.1":                          Open,
		"License-Expression: GPL-2.0-only WITH Something-else":                                 Copyleft,
		"License-Expression: AGPL-3.0-only WITH GCC-exception-3.1":                             Copyleft,
		"License-Expression: GPL-3.0-only WITH GCC-exception-invented":                         Copyleft,
		"License-Expression: MIT\n  AND GPL-3.0-only":                                          Copyleft,
		"License-Expression: GPL-3.0-only\nLicense-Expression: MIT":                            Unknown,
		"License-Expression: MIT\nSummary: " + strings.Repeat("x", 2<<20):                      Unknown,
		"License-Expression: GPL-invented WITH GCC-exception-3.1":                              Copyleft,
		"License-Expression: LGPL-invented":                                                    Unknown,
		"License-Expression: MIT\nLicense-Expression GPL-3.0-only":                             Unknown,
		"License-Expression: MIT\nSummary: x" + strings.Repeat("\n x", 1<<20):                  Unknown,
		"License-Expression: MIT\nLicense-Expression : GPL-3.0-only":                           Unknown,
		"License-Expression: SSPL-1.0":                                                         Restricted,
		"License-Expression: LicenseRef-NVIDIA-Proprietary":                                    Restricted,
		"License-Expression: LicenseRef-Own":                                                   Unknown,
		"License-Expression: MIT AND":                                                          Unknown,
		"License-Expression: MIT)":                                                             Unknown,
		"License-Expression: (MIT":                                                             Unknown,
		"License-Expression: " + strings.Repeat("(", 5000) + "MIT":                             Unknown,
		"Classifier: License :: OSI Approved :: BSD License":                                   Open,
		"Classifier: License :: OSI Approved :: Mozilla Public License 2.0 (MPL 2.0)":          Shared,
		"Classifier: License :: OSI Approved :: GNU General Public License v3 (GPLv3)":         Copyleft,
		"Classifier: License :: OSI Approved :: GNU Affero General Public License v3":          Copyleft,
		"Classifier: License :: OSI Approved :: GNU Lesser General Public License v3 (LGPLv3)": Shared,
		"Classifier: License :: Other/Proprietary License":                                     Restricted,
		"Classifier: License :: OSI Approved":                                                  Unknown,
		"Classifier: License :: OSI Approved :: MIT License\nClassifier: License :: OSI Approved :: GNU General Public License v3 (GPLv3)": Copyleft,
		"Classifier: License :: OSI Approved :: GNU General Public License v3 (GPLv3)\nClassifier: License :: OSI Approved :: MIT License": Copyleft,
		"License: MIT":              Open,
		"License: see the file":     Unknown,
		"License: UNKNOWN":          Unknown,
		"Summary: nothing":          Unknown,
		"\nLicense-Expression: MIT": Unknown, // in the description
	} {
		got := licence(strings.NewReader("Metadata-Version: 2.4\nName: A_b\nVersion: 1\n" + stated + "\n"))
		if got.Kind != want || got.Name != "a-b" && got.Kind != Unknown {
			t.Errorf("%.90q is %s, not %s", stated, got.Kind, want)
		}
	}
}

func TestOnlyWhatWasAskedForIsKept(t *testing.T) {
	set := t.TempDir()
	for folder, text := range map[string]string{
		"lamp-1": "Name: lamp\nVersion: " + strings.Repeat("1", 1<<19) + "\nLicense-Expression: MIT\n",
		"bulb-1": "Name: bulb\nLicense-Expression: MIT\n", "bulb-2": "Name: bulb\nLicense-Expression: GPL-3.0-only\n",
		"other-1": "Name: other\nLicense-Expression: MIT\n",
	} {
		dir := filepath.Join(set, folder+".dist-info")
		if err := errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(filepath.Join(dir, "METADATA"), []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := licences(t.Context(), set, []Package{{Name: "lamp", Version: "1"}, {Name: "bulb", Version: "1"}, {Name: "none", Version: "1"}})
	want := []Licence{{Name: "lamp", Version: "1", Licence: "MIT", Kind: Open}, {Name: "bulb", Version: "1", Kind: Unknown}, {Name: "none", Version: "1", Kind: Unknown}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
}
