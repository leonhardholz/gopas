package check

import (
	"go/format"
	"strings"
	"testing"
)

func TestDropParens(t *testing.T) {
	for in, want := range map[string]string{
		"x = (((a[(2)] + 1) * 2) - 4)":               "x = (a[2]+1)*2 - 4",
		"x = (a - (b - c))":                          "x = a - (b - c)",
		"x = ((a - b) - c)":                          "x = a - b - c",
		"x = (a - (b * c))":                          "x = a - b*c",
		"x = (a / (*p))":                             "x = a / (*p)",
		"x = (a - (-(5)))":                           "x = a - (-5)",
		"x = (-(a + b))":                             "x = -(a + b)",
		"x = (-(-(a)))":                              "x = -(-a)",
		"x = !((a == b))":                            "x = !(a == b)",
		"(*p).a[((i) + 1)] = 1":                      "p.a[i+1] = 1",
		"(*p).Reset()":                               "(*p).Reset()",
		"((*p).f).Reset()":                           "p.f.Reset()",
		"(*(*p)).a = 1":                              "(*p).a = 1",
		"(*(*(*p)).q).b = 1":                         "(*p).q.b = 1",
		"(*p) = (*(*q))":                             "*p = *(*q)",
		"f((&((*p).a)), ((x)))":                      "f(&p.a, x)",
		"x := (&((*p)))":                             "x := &*p",
		"x = (*T)(p)":                                "x = (*T)(p)",
		"x = ((*p))[:]":                              "x = p[:]",
		"if (x == (T{1})) {\n\t}":                    "if x == (T{1}) {\n\t}",
		"if (f((T{1})) == (y)) {\n\t}":               "if f(T{1}) == y {\n\t}",
		"if ((a > 0) && ((b != 3))) || !(c) {\n\t}":  "if a > 0 && b != 3 || !c {\n\t}",
		"if ((a || b) && (c || d)) {\n\t}":           "if (a || b) && (c || d) {\n\t}",
		"x = (1) /* ((2)) */ + len(\"((\") // ((a))": "x = 1 /* ((2)) */ + len(\"((\") // ((a))",
	} {
		const head = "package main\n\nfunc f() {\n\t"
		got, err := dropParens(head + in + "\n}\n")
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		pretty, err := format.Source([]byte(got))
		if err != nil {
			t.Fatalf("%s: %v\n%s", in, err, got)
		}
		if got := strings.TrimSuffix(strings.TrimPrefix(string(pretty), head), "\n}\n"); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", in, got, want)
		}
	}
}
