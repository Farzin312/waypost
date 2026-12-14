// Package ui carries just the source and locked build inputs for the optional UI tool.
package ui

import "embed"

// Source is unpacked only when a project needs the UI tool.
//
//go:embed package.json package-lock.json tsconfig*.json scripts/postbuild.mjs src
var Source embed.FS
