package emit

import "testing"

func TestUnparen(t *testing.T) {
	for in, want := range map[string]string{
		"(a == b)":       "a == b",
		"((a == b))":     "(a == b)",
		"(a) + (b)":      "(a) + (b)",
		"a == b":         "a == b",
		"(f(x) == g(y))": "f(x) == g(y)",
		`(s == ")")`:     `(s == ")")`,
		"()":             "",
		"(":              "(",
	} {
		if got := unparen(in); got != want {
			t.Errorf("unparen(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReturned(t *testing.T) {
	for in, want := range map[string]string{
		"std::move(t1_)":   "t1_",
		"std::move(t12_)":  "t12_",
		"std::move(x_0)":   "x_0", // a local that holds a growable list
		"std::move(t1_).h": "std::move(t1_).h",
		"t1_":              "t1_",
		"std::move(t_)":    "t_",
		"std::move(f(x))":  "std::move(f(x))",
	} {
		if got := returned(in); got != want {
			t.Errorf("returned(%q) = %q, want %q", in, got, want)
		}
	}
}
