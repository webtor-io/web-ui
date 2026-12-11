package auth

import (
	"os"
	"testing"

	"github.com/urfave/cli"
)

// The core API key reaches Auth from SUPERTOKENS_API_KEY or
// --supertokens-api-key; with neither it stays empty and no key is sent.
func TestAPIKeyFromFlagOrEnv(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		args      []string
		want      string
	}{
		{"env", "env-key-41c2", nil, "env-key-41c2"},
		{"flag", "", []string{"--" + supertokensAPIKeyFlag, "flag-key-7d0a"}, "flag-key-7d0a"},
		{"neither", "", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SUPERTOKENS_API_KEY", tc.env) // restored after the test
			if tc.env == "" {
				_ = os.Unsetenv("SUPERTOKENS_API_KEY")
			}
			var got *Auth
			app := cli.NewApp()
			app.Flags = RegisterFlags(nil)
			app.Action = func(c *cli.Context) error {
				got = New(c, nil, nil)
				return nil
			}
			if err := app.Run(append([]string{"web-ui"}, tc.args...)); err != nil {
				t.Fatal(err)
			}
			if got.apiKey != tc.want {
				t.Errorf("apiKey %q, want %q", got.apiKey, tc.want)
			}
		})
	}
}
