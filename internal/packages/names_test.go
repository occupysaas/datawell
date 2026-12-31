package packages

import (
	"slices"
	"strings"
	"testing"
)

func TestWhatMayBeAskedFor(t *testing.T) {
	for asked, want := range map[string]string{
		"pandas": "pandas", " Pandas ": "pandas", "pandas>=2,<3": "pandas>=2,<3", "pandas >= 2 , < 3": "pandas>=2,<3",
		"My_Odd..Name==1.0": "my-odd-name==1.0", "a[b,c]~=1.4": "a[b,c]~=1.4", "x==1.*": "x==1.*", "x==1!2.0+local.1": "x==1!2.0+local.1",
	} {
		got, err := Read([]string{asked})
		if err != nil || len(got) != 1 || got[0].Line != want {
			t.Errorf("%q gives %v, %v", asked, got, err)
		}
	}
}

func TestWhatIsRefused(t *testing.T) {
	for _, asked := range []string{
		"", "-", "-r other.txt", "--index-url=https://example.com", "-e .", ".", "./x", "/etc/passwd", "../x", "x.whl/y",
		"x @ https://example.com/x.whl", "x@https://example.com/x.whl", "https://example.com/x.whl", "git+https://example.com/x", "file:///x",
		"x\n--index-url https://example.com", "x\r--pre", "x\t", "x\n", "x\x00", "x # note", "x; python_version > '3'", "x --hash=sha256:00",
		"x==1 y==2", "x==", "x>=1,", "x[", "x[]", "x[a", "x==$HOME", "x==`id`", "pаndas", strings.Repeat("a", 201),
	} {
		if got, err := Read([]string{asked}); err == nil {
			t.Errorf("%q was taken as %v", asked, got)
		}
	}
	if _, err := Read(slices.Repeat([]string{"x"}, mostNames+1)); err == nil {
		t.Error("a list without end was taken")
	}
}

func TestTheOrderDoesntMatter(t *testing.T) {
	a, _ := Read([]string{"b", "a>1", "B"})
	b, _ := Read([]string{"a > 1", "b"})
	if !slices.Equal(a, b) || len(a) != 2 {
		t.Errorf("%v and %v", a, b)
	}
}
