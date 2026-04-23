package entitle

import (
	"fmt"
	"path"
	"strings"
	"sync"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
)

// Engine is the in-memory ABAC policy store and evaluator.
// Evaluation order:
//  1. Collect all policies whose subject, action, and resource glob-match the request.
//  2. If any DENY matches → reject (deny takes precedence).
//  3. If at least one ALLOW matches → permit.
//  4. Default → deny.
type Engine struct {
	mu       sync.RWMutex
	policies map[string]*pb.Policy // id → policy
}

func New() *Engine {
	return &Engine{policies: make(map[string]*pb.Policy)}
}

// Set stores or replaces a policy by ID.
func (e *Engine) Set(policy *pb.Policy) {
	e.mu.Lock()
	e.policies[policy.Id] = policy
	e.mu.Unlock()
}

// Delete removes a policy by ID. Returns false if the ID was not found.
func (e *Engine) Delete(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.policies[id]; !ok {
		return false
	}
	delete(e.policies, id)
	return true
}

// List returns all policies whose subject starts with subjectPrefix.
// An empty prefix returns all policies.
func (e *Engine) List(subjectPrefix string) []*pb.Policy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []*pb.Policy
	for _, p := range e.policies {
		if subjectPrefix == "" || strings.HasPrefix(p.Subject, subjectPrefix) {
			out = append(out, p)
		}
	}
	return out
}

// CheckResult is the outcome of a single policy evaluation.
type CheckResult struct {
	Allowed bool
	Reason  string
}

// Check evaluates whether (subject, action, resource) is permitted.
func (e *Engine) Check(subject, action, resource string) CheckResult {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var allowedBy string

	for _, p := range e.policies {
		if !globMatch(p.Subject, subject) {
			continue
		}
		if !globMatch(p.Action, action) {
			continue
		}
		if !globMatch(p.Resource, resource) {
			continue
		}

		switch p.Effect {
		case pb.PolicyEffect_POLICY_EFFECT_DENY:
			return CheckResult{
				Allowed: false,
				Reason:  fmt.Sprintf("denied by policy %q", p.Id),
			}
		case pb.PolicyEffect_POLICY_EFFECT_ALLOW:
			allowedBy = p.Id
		}
	}

	if allowedBy != "" {
		return CheckResult{
			Allowed: true,
			Reason:  fmt.Sprintf("allowed by policy %q", allowedBy),
		}
	}

	return CheckResult{
		Allowed: false,
		Reason:  "no matching allow policy",
	}
}

// globMatch reports whether pattern matches s using shell glob rules.
// * matches any sequence of characters. Patterns never contain slashes in
// our domain so path.Match is a correct and simple choice.
func globMatch(pattern, s string) bool {
	if pattern == "*" {
		return true
	}
	matched, err := path.Match(pattern, s)
	return err == nil && matched
}
