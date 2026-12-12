package main

// Print queue methods of the App: the state, and pause, resume, cancel and clear.

import "p1labelstudio/internal/queue"

// QueueState returns the print queue.
func (a *App) QueueState() queue.Snapshot { return a.queue.State() }

// QueuePause stops after the label being printed.
func (a *App) QueuePause() { a.queue.Pause() }

// QueueResume continues, beginning with the label that failed (if any).
func (a *App) QueueResume() { a.queue.Resume() }

// QueueCancel drops a label that has not been printed completely.
func (a *App) QueueCancel(id int) error { return a.queue.Cancel(id) }

// QueueClearDone removes the finished labels from the list.
func (a *App) QueueClearDone() { a.queue.ClearDone() }
