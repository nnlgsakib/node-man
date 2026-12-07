// Package chains: the chain kinds the dashboard knows, one directory each: chain.yaml (the
// Chain), explorer.yaml (a template, optional) and network.yaml (how to make a new network).
package chains

import "embed"

//go:embed */*.yaml */*.md
var FS embed.FS
