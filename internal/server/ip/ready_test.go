package ip

import (
	"errors"
	"testing"

	"acmux/internal/protocol"
)

func TestReadyRequiresEveryChallengeAndAcceptsRepeatedConfirmation(t *testing.T) {
	service := New(t.Context(), nil)
	t.Cleanup(service.Close)
	item := &entry{
		order: protocol.Order{
			Status:     protocol.AwaitingChallenge,
			Challenges: []protocol.Challenge{{ID: 11}, {ID: 22}},
		},
		ids:   []int{11, 22},
		ready: make(chan struct{}),
	}
	service.orders["request"] = item

	err := service.Ready("request", []int{11})

	if !errors.Is(err, ErrConflict) {
		t.Fatalf("Ready with a partial challenge set = %v, want %v", err, ErrConflict)
	}
	order, _, _, err := service.Snapshot("request")
	if err != nil {
		t.Fatal(err)
	}
	if order.Status != protocol.AwaitingChallenge || len(order.Challenges) != 2 {
		t.Fatalf("partial confirmation: status = %q, challenges = %v, want awaiting challenge with both challenges",
			order.Status, order.Challenges)
	}
	select {
	case <-item.ready:
		t.Fatal("partial confirmation released the order")
	default:
	}

	if err = service.Ready("request", []int{22, 11}); err != nil {
		t.Fatalf("Ready with the complete challenge set: %v", err)
	}
	if err = service.Ready("request", []int{11, 22}); err != nil {
		t.Fatalf("Ready with a repeated confirmation: %v", err)
	}

	order, _, _, err = service.Snapshot("request")
	if err != nil {
		t.Fatal(err)
	}
	if order.Status != protocol.Validating || len(order.Challenges) != 0 {
		t.Errorf("complete confirmation: status = %q, challenges = %v, want validating with no challenges",
			order.Status, order.Challenges)
	}
	select {
	case <-item.ready:
	default:
		t.Error("complete confirmation did not release the order")
	}
}
