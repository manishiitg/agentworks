// Package pythonruntime holds the static inspector for saved Python workflow
// source. It parses the source without importing or running it.
package pythonruntime

import _ "embed"

// SourceInspector parses authored Python without importing it. Optional static
// type notes use an installed checker; they never decide save/run admission.
//
//go:embed inspect_source.py
var SourceInspector string
