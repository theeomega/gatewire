// Package server implements port allocation for TCP tunnels
package server

import (
	"fmt"
	"sync"
)

// PortAllocator manages port allocation for TCP tunnels
type PortAllocator struct {
	minPort   int
	maxPort   int
	allocated map[int]bool
	nextPort  int
	mu        sync.Mutex
}

// NewPortAllocator creates a new port allocator
func NewPortAllocator(minPort, maxPort int) *PortAllocator {
	if minPort <= 0 || maxPort <= 0 || minPort > maxPort {
		panic(fmt.Sprintf("invalid port range: minPort=%d, maxPort=%d (need 0 < minPort <= maxPort)", minPort, maxPort))
	}
	return &PortAllocator{
		minPort:   minPort,
		maxPort:   maxPort,
		allocated: make(map[int]bool),
		nextPort:  minPort,
	}
}

// Allocate allocates the next available port
func (pa *PortAllocator) Allocate() (int, error) {
	pa.mu.Lock()
	defer pa.mu.Unlock()

	// Try to find an available port starting from nextPort
	startPort := pa.nextPort
	for {
		if !pa.allocated[pa.nextPort] {
			port := pa.nextPort
			pa.allocated[port] = true
			pa.nextPort++
			if pa.nextPort > pa.maxPort {
				pa.nextPort = pa.minPort
			}
			return port, nil
		}

		pa.nextPort++
		if pa.nextPort > pa.maxPort {
			pa.nextPort = pa.minPort
		}

		// We've wrapped around
		if pa.nextPort == startPort {
			return 0, fmt.Errorf("no ports available")
		}
	}
}

// AllocateSpecific allocates a specific port
func (pa *PortAllocator) AllocateSpecific(port int) (int, error) {
	pa.mu.Lock()
	defer pa.mu.Unlock()

	if port < pa.minPort || port > pa.maxPort {
		return 0, fmt.Errorf("port %d out of range [%d, %d]", port, pa.minPort, pa.maxPort)
	}

	if pa.allocated[port] {
		return 0, fmt.Errorf("port %d already allocated", port)
	}

	pa.allocated[port] = true
	return port, nil
}

// Release releases a previously allocated port
func (pa *PortAllocator) Release(port int) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	delete(pa.allocated, port)
}

// IsAllocated checks if a port is allocated
func (pa *PortAllocator) IsAllocated(port int) bool {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	return pa.allocated[port]
}

// AllocatedCount returns the number of allocated ports
func (pa *PortAllocator) AllocatedCount() int {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	return len(pa.allocated)
}
