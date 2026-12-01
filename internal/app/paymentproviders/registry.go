package paymentproviders

import "strings"

// Registry holds the configured providers in operator-declared preference
// order. The first provider serves the displayed catalog; because each provider
// claims one currency, an operator with both a USD and a RUB gateway exposes
// both currencies.
type Registry struct {
	all []Provider
}

// NewRegistry builds a registry from the configured providers, ordered by the
// supplied id list. Providers whose id is absent from order keep their
// construction order after those that are listed. Unknown ids are ignored.
func NewRegistry(order []string, providers ...Provider) *Registry {
	rank := make(map[string]int, len(order))
	for i, id := range order {
		rank[id] = i
	}
	ordered := make([]Provider, 0, len(providers))
	for _, listed := range order {
		for _, p := range providers {
			if p != nil && p.ID() == listed && !containsProvider(ordered, p) {
				ordered = append(ordered, p)
			}
		}
	}
	for _, p := range providers {
		if p != nil && !containsProvider(ordered, p) {
			ordered = append(ordered, p)
		}
	}
	return &Registry{all: ordered}
}

func containsProvider(list []Provider, needle Provider) bool {
	for _, p := range list {
		if p != nil && p.ID() == needle.ID() {
			return true
		}
	}
	return false
}

// All returns the configured providers in order.
func (r *Registry) All() []Provider {
	if r == nil {
		return nil
	}
	return r.all
}

// ByID returns the provider with the given id. The id is matched
// case-insensitively and trimmed, so an operator's mixed-case provider id still
// resolves the same rail.
func (r *Registry) ByID(id string) (Provider, bool) {
	if r == nil {
		return nil, false
	}
	id = strings.TrimSpace(id)
	for _, p := range r.all {
		if strings.EqualFold(p.ID(), id) {
			return p, true
		}
	}
	return nil, false
}

// First returns the preferred provider.
func (r *Registry) First() (Provider, bool) {
	if r == nil || len(r.all) == 0 {
		return nil, false
	}
	return r.all[0], true
}

// Empty reports whether no provider is configured.
func (r *Registry) Empty() bool { return r == nil || len(r.all) == 0 }

// IDs returns the configured provider ids in order.
func (r *Registry) IDs() []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.all))
	for _, p := range r.all {
		out = append(out, p.ID())
	}
	return out
}
