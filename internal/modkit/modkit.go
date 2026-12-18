// Package modkit holds the module's side of the core's wire protocol that the public kit
// leaves to each module: the context token header and the module's id form. Packaging,
// signing and the quiesce contract come from the core's public kit, pkg/modulekit.
package modkit

// ContextHeader carries a viewer's context token on calls to the module and on the
// module's calls back to the core.
const ContextHeader = "X-Togavsu-Context-Token"
