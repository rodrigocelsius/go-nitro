package main

import (
	"go/version"
	"strings"
)

// frameworkVersion is the go-nitro release that generated projects require.
// scripts/release.sh refuses to tag a release while it differs from the
// version being released, so a new CLI never scaffolds an older framework.
const frameworkVersion = "v3.0.0"

// minGo is the oldest Go release the framework supports: the go line of every
// module, of the generated projects and of their Docker images. modsync reads
// it from here.
const minGo = "1.27.0"

// minGoMinor is minGo without the patch ("1.27"), as in golang:1.27-alpine.
var minGoMinor = strings.TrimPrefix(version.Lang("go"+minGo), "go")
