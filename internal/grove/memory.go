package grove

import groveeng "github.com/provasign/grove/pkg/grove"

// LimitMemory keeps the process within what the machine or container has
// (GOMEMLIMIT overrides it). Called once, by main.
func LimitMemory() { groveeng.LimitMemory() }
