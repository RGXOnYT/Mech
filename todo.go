package mech

import (
	"fmt"
	"strings"
	"sync"
)

// The todo list is the agent's own short-term memory of a job: what is left
// to do, what is done. It lives with the workspace, because that is the one
// thing the tool executor and the window both hold.

// Todo is one item on the list.
type Todo struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// todoList is the list itself, guarded by its own lock: the tool runs on the
// runtime's goroutine and the window reads it from another.
type todoList struct {
	mu    sync.Mutex
	items []Todo
}

// TodoStore is the project's todo list.
type TodoStore struct{ list todoList }

// AddTodo adds an item. An item that is already there is not added twice.
func (s *TodoStore) AddTodo(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	s.list.mu.Lock()
	defer s.list.mu.Unlock()
	for _, t := range s.list.items {
		if strings.EqualFold(t.Text, text) {
			return false
		}
	}
	s.list.items = append(s.list.items, Todo{Text: text})
	return true
}

// RemoveTodo drops an item.
func (s *TodoStore) RemoveTodo(text string) bool {
	text = strings.TrimSpace(text)
	s.list.mu.Lock()
	defer s.list.mu.Unlock()
	for i, t := range s.list.items {
		if strings.EqualFold(t.Text, text) {
			s.list.items = append(s.list.items[:i], s.list.items[i+1:]...)
			return true
		}
	}
	return false
}

// SetTodoDone checks or unchecks an item.
func (s *TodoStore) SetTodoDone(text string, done bool) bool {
	text = strings.TrimSpace(text)
	s.list.mu.Lock()
	defer s.list.mu.Unlock()
	for i, t := range s.list.items {
		if strings.EqualFold(t.Text, text) {
			s.list.items[i].Done = done
			return true
		}
	}
	return false
}

// Todos returns a copy of the list.
func (s *TodoStore) Todos() []Todo {
	s.list.mu.Lock()
	defer s.list.mu.Unlock()
	out := make([]Todo, len(s.list.items))
	copy(out, s.list.items)
	return out
}

// TodoAction performs one action on the list and describes what happened.
func (s *TodoStore) TodoAction(action, text string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "add", "new":
		if s.AddTodo(text) {
			return fmt.Sprintf("Added: %s", strings.TrimSpace(text)), nil
		}
		return "That item is already on the list", nil
	case "remove", "delete", "drop":
		if s.RemoveTodo(text) {
			return fmt.Sprintf("Removed: %s", strings.TrimSpace(text)), nil
		}
		return fmt.Sprintf("No item called %q", strings.TrimSpace(text)), nil
	case "check", "done", "complete":
		if s.SetTodoDone(text, true) {
			return fmt.Sprintf("Done: %s", strings.TrimSpace(text)), nil
		}
		return fmt.Sprintf("No item called %q", strings.TrimSpace(text)), nil
	case "uncheck", "not done", "todo":
		if s.SetTodoDone(text, false) {
			return fmt.Sprintf("Unchecked: %s", strings.TrimSpace(text)), nil
		}
		return fmt.Sprintf("No item called %q", strings.TrimSpace(text)), nil
	case "list", "show", "":
		items := s.Todos()
		if len(items) == 0 {
			return "The list is empty", nil
		}
		var b strings.Builder
		for _, t := range items {
			mark := " "
			if t.Done {
				mark = "x"
			}
			fmt.Fprintf(&b, "[%s] %s\n", mark, t.Text)
		}
		return strings.TrimRight(b.String(), "\n"), nil
	}
	return "", fmt.Errorf("unknown todo action %q — use add, remove, check, uncheck or list", action)
}
