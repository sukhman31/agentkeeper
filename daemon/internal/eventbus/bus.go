package eventbus

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Subscription is returned by Subscribe. Range over Ch() to receive events.
// The channel is closed automatically when the context passed to Subscribe
// is cancelled — so a plain `for event := range sub.Ch()` loop exits cleanly
// when the subscriber disconnects or shuts down.
type Subscription struct {
	topics []string
	ch     chan *pb.Event
}

// Ch returns the read-only event channel for this subscription.
func (s *Subscription) Ch() <-chan *pb.Event {
	return s.ch
}

func (s *Subscription) matches(topic string) bool {
	if len(s.topics) == 0 {
		return true // empty topic list = wildcard, receives everything
	}
	for _, t := range s.topics {
		if strings.HasPrefix(topic, t) {
			return true
		}
	}
	return false
}

// Bus is the central in-process pub/sub broker. Internal subsystems call
// Publish directly; external agents receive events via the gRPC Watch RPC
// which bridges a Subscription onto a server-streaming connection.
//
// Thread-safe: multiple goroutines may call Publish and Subscribe concurrently.
type Bus struct {
	mu          sync.RWMutex
	subscribers []*Subscription
	seq         atomic.Uint64
}

func New() *Bus {
	return &Bus{}
}

// Publish sends an event to all subscribers whose topic prefix matches.
// payload must be a registered proto message (all generated types qualify).
// Slow subscribers are never blocked — their channel buffer absorbs bursts,
// and events are dropped if the buffer is full.
func (b *Bus) Publish(ctx context.Context, topic string, payload proto.Message) error {
	packed, err := anypb.New(payload)
	if err != nil {
		return fmt.Errorf("eventbus: marshal payload for topic %q: %w", topic, err)
	}

	event := &pb.Event{
		Topic:          topic,
		Payload:        packed,
		SequenceNumber: b.seq.Add(1),
		OccurredAt:     timestamppb.New(time.Now()),
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	for _, sub := range b.subscribers {
		if sub.matches(topic) {
			select {
			case sub.ch <- event:
			default: // subscriber is full; drop rather than stall the publisher
			}
		}
	}
	return nil
}

// Subscribe registers a new subscriber for the given topic prefixes and
// returns a Subscription whose channel delivers matching events.
// When ctx is cancelled the subscription is removed and its channel is closed.
func (b *Bus) Subscribe(ctx context.Context, topics []string) *Subscription {
	sub := &Subscription{
		topics: topics,
		ch:     make(chan *pb.Event, 64),
	}

	b.mu.Lock()
	b.subscribers = append(b.subscribers, sub)
	b.mu.Unlock()

	go func() {
		<-ctx.Done()
		b.mu.Lock()
		for i, s := range b.subscribers {
			if s == sub {
				b.subscribers = append(b.subscribers[:i], b.subscribers[i+1:]...)
				break
			}
		}
		b.mu.Unlock()
		close(sub.ch)
	}()

	return sub
}
