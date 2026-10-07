package desk

import "context"

// Who is at a desk matters when the desk is someone's own desktop: a person
// has all of it, an agent only what its owner shared. A VM desk does not care.
//
// A desktop can be served to other machines (bangboo local serve), and then
// the machine asking says, in RoleHeader, that it asks for an agent, so the
// desktop's own share decides. Asking as an agent can only ever narrow what a
// caller may do, so the header needs no proof; the token or the network that
// let the caller in is what says it may act as a person.

// RoleHeader is how a request says it comes from an agent: "agent".
const RoleHeader = "X-Bangboo-Role"

type agentKey struct{}

// AsAgent marks ctx as an agent's. The tools mark every call they make, and
// a desk on another machine hears it in RoleHeader.
func AsAgent(ctx context.Context) context.Context {
	return context.WithValue(ctx, agentKey{}, true)
}

// IsAgent is whether ctx was marked by AsAgent.
func IsAgent(ctx context.Context) bool {
	v, _ := ctx.Value(agentKey{}).(bool)
	return v
}
