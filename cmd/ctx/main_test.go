package main

import "testing"

func TestDataDir(t *testing.T) {
	const home = "/home/user"

	tests := []struct {
		name     string
		override string
		vault    string
		dataHome string
		want     string
	}{
		{
			name:     "CTX_DIR wins over everything",
			override: "/custom/ctx",
			vault:    "/vault",
			dataHome: "/xdg/data",
			want:     "/custom/ctx",
		},
		{
			name:     "OBSIDIAN_VAULT stores under .learn/ctx",
			vault:    "/vault",
			dataHome: "/xdg/data",
			want:     "/vault/.learn/ctx",
		},
		{
			name:     "XDG_DATA_HOME fallback",
			dataHome: "/xdg/data",
			want:     "/xdg/data/ctx",
		},
		{
			name: "default under home",
			want: "/home/user/.local/share/ctx",
		},
		{
			name:     "relative XDG_DATA_HOME is ignored",
			dataHome: "relative/data",
			want:     "/home/user/.local/share/ctx",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := dataDir(home, tt.override, tt.vault, tt.dataHome)
			if got != tt.want {
				t.Fatalf("dataDir = %q, want %q", got, tt.want)
			}
		})
	}
}
