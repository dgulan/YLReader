package service

import (
	"container/list"
	"context"
	"sync"

	"github.com/google/uuid"
)

// searchAdmission shares the execution budget among waiting users, then among
// each user's waiting requests. Workers enqueue only the source they can run.
type searchAdmission struct {
	mu     sync.Mutex
	active int
	users  list.List // *searchWaitingUser, in admission order
	byID   map[uuid.UUID]*searchWaitingUser
}

type searchWaitingUser struct {
	requests list.List // *searchAdmissionRequest
	entry    *list.Element
}

// A request retains its identity across all of its workers. Only requests
// with waiting workers are linked into the admission queue.
type searchAdmissionRequest struct {
	userID  uuid.UUID
	waiters list.List // chan struct{}
	entry   *list.Element
}

func (a *searchAdmission) acquire(ctx context.Context, request *searchAdmissionRequest) error {
	a.mu.Lock()
	if err := ctx.Err(); err != nil {
		a.mu.Unlock()
		return err
	}
	// A release dispatches waiting work under mu before exposing an idle slot.
	if a.active < searchConcurrency {
		a.active++
		a.mu.Unlock()
		return nil
	}
	ready := make(chan struct{})
	if request.entry == nil {
		user := a.byID[request.userID]
		if user == nil {
			user = &searchWaitingUser{}
			user.entry = a.users.PushBack(user)
			if a.byID == nil {
				a.byID = make(map[uuid.UUID]*searchWaitingUser)
			}
			a.byID[request.userID] = user
		}
		request.entry = user.requests.PushBack(request)
	}
	waiter := request.waiters.PushBack(ready)
	a.mu.Unlock()

	select {
	case <-ready:
		// A canceled worker may observe both signals at once.
		if err := ctx.Err(); err != nil {
			a.release()
			return err
		}
		return nil
	case <-ctx.Done():
		a.mu.Lock()
		select {
		case <-ready:
			a.active--
		default:
			a.remove(request, waiter)
		}
		a.dispatch()
		a.mu.Unlock()
		return ctx.Err()
	}
}

func (a *searchAdmission) release() {
	a.mu.Lock()
	a.active--
	a.dispatch()
	a.mu.Unlock()
}

// dispatch and remove require mu. Closing ready transfers one slot to its
// worker, which releases it even if canceled before it starts the source.
func (a *searchAdmission) dispatch() {
	for a.active < searchConcurrency && a.users.Len() > 0 {
		user := a.users.Front().Value.(*searchWaitingUser)
		request := user.requests.Front().Value.(*searchAdmissionRequest)
		waiter := request.waiters.Front()
		a.remove(request, waiter)
		if request.entry != nil {
			user.requests.MoveToBack(request.entry)
		}
		if user.requests.Len() > 0 {
			a.users.MoveToBack(user.entry)
		}
		a.active++
		close(waiter.Value.(chan struct{}))
	}
}

func (a *searchAdmission) remove(request *searchAdmissionRequest, waiter *list.Element) {
	request.waiters.Remove(waiter)
	if request.waiters.Len() > 0 {
		return
	}
	user := a.byID[request.userID]
	user.requests.Remove(request.entry)
	request.entry = nil
	if user.requests.Len() == 0 {
		a.users.Remove(user.entry)
		delete(a.byID, request.userID)
		if a.users.Len() == 0 {
			a.byID = nil
		}
	}
}
