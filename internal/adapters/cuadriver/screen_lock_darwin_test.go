package cuadriver

import "testing"

func TestParseDarwinScreenLocked(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "console locked",
			out:  `  "IOConsoleLocked" = Yes` + "\n",
			want: true,
		},
		{
			name: "cgs session locked inline",
			out:  `  "IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes,"CGSSessionScreenIsLocked"=Yes,"kCGSSessionUserIDKey"=501})`,
			want: true,
		},
		{
			name: "unlocked",
			out:  `  "IOConsoleLocked" = No` + "\n" + `  "IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes,"CGSSessionScreenIsLocked"=No})`,
			want: false,
		},
		{
			name: "missing keys",
			out:  `  "IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes})`,
			want: false,
		},
		{
			name: "prefix must not match",
			out:  `  "IOConsoleLocked" = Yesterday`,
			want: false,
		},
		{
			name: "empty",
			out:  "",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseDarwinScreenLocked(tc.out); got != tc.want {
				t.Fatalf("parseDarwinScreenLocked() = %v, want %v", got, tc.want)
			}
		})
	}
}
