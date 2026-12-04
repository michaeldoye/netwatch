package buildinfo

import "testing"

func TestNormalise(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "release version is kept", in: "v1.2.3", want: "v1.2.3"},
		{name: "dev is kept", in: "dev", want: "dev"},
		{name: "empty falls back to dev", in: "", want: "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := normalise(tt.in); got != tt.want {
				t.Errorf("normalise(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestDefaultBuild(t *testing.T) {
	t.Parallel()
	if got, want := Version(), "dev"; got != want {
		t.Errorf("Version() = %q, want %q", got, want)
	}
	if got, want := String(), "netwatch dev"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}
