package main

import (
	"bytes"
	"strings"
	"testing"
	"text/template"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// The app.toml that `tscd init` writes has the distro module's
// [distro.queries] section with its defaults, and the app reads it back as
// those defaults (distrotypes.ReadQueryOptions, as NewChainApp does).
func TestAppTomlHasTheDistroQueriesSection(t *testing.T) {
	tmpl, cfg := initAppConfig(8878799)
	require.Contains(t, tmpl, "[distro.queries]")
	parsed, err := template.New("app").Parse(tmpl)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, parsed.Execute(&out, cfg))
	require.Contains(t, out.String(), "\n[distro.queries]\n")
	// The options under the names the module reads, and not the retired
	// audit, which a node refuses to start with when it is true.
	for _, key := range []string{"max-page-size", "module-audit", "distribution-audit", "tally-preview", "challenge-support"} {
		require.Contains(t, out.String(), "\n"+key+" = ", key)
	}
	require.NotContains(t, out.String(), "\naudit = ")

	v := viper.New()
	v.SetConfigType("toml")
	require.NoError(t, v.ReadConfig(strings.NewReader(out.String())))
	got, err := distrotypes.ReadQueryOptions(v)
	require.NoError(t, err)
	require.Equal(t, distrotypes.DefaultQueryOptions(), got)
	require.Equal(t, distrotypes.DefaultAppConfig(), cfg.(CustomAppConfig).Distro)

	// An app.toml from before v4.3 has no such section: the defaults.
	got, err = distrotypes.ReadQueryOptions(viper.New())
	require.NoError(t, err)
	require.Equal(t, distrotypes.DefaultQueryOptions(), got)
}
