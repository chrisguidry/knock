package main

// knock writes one line on stderr when a failure starts and one when it
// ends, with its source's own text. Probes and steady passes write
// nothing, because their results are in the series and the status.

import (
	"fmt"
	"io"
	"sync"
)

// lineLog writes whole lines from the pass and the probe schedule,
// which run on different goroutines.
type lineLog struct {
	mutex sync.Mutex
	out   io.Writer
	// faults holds the failure that started for each subject and topic,
	// so a failure that repeats on every pass writes one line. A topic
	// names one kind of work on the subject, such as a status write, so a
	// failure of one does not hide a failure of another.
	faults map[string]map[string]string
}

// The topics of a subject's failures. A reconcile's own failure has
// the empty topic.
const (
	topicReconcile = ""
	topicStatus    = "status"
)

func newLineLog(out io.Writer) *lineLog {
	return &lineLog{out: out, faults: map[string]map[string]string{}}
}

// fault writes "subject: message" when a failure of the subject and
// topic starts. A failure that lasts writes nothing more, whatever the
// text of the errors that follow, because an error's text can change
// on every attempt.
func (l *lineLog) fault(subject, topic, message string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if _, found := l.faults[subject][topic]; found {
		return
	}
	if l.faults[subject] == nil {
		l.faults[subject] = map[string]string{}
	}
	l.faults[subject][topic] = message
	_, _ = fmt.Fprintf(l.out, "%s: %s\n", subject, message)
}

// clear ends the failure of a subject and topic, and writes one line
// that says it ended.
func (l *lineLog) clear(subject, topic string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if _, found := l.faults[subject][topic]; !found {
		return
	}
	delete(l.faults[subject], topic)
	what := "recovered"
	if topic != topicReconcile {
		what = topic + " recovered"
	}
	_, _ = fmt.Fprintf(l.out, "%s: %s\n", subject, what)
}
