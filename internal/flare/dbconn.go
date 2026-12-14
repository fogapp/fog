package flare

import (
	"regexp"
	"strings"
)

// LostDatabase reports whether the event is an app losing its connection
// to Postgres — the server went away, restarted, or wasn't up yet — as
// opposed to anything Postgres itself said about the app's work. These are
// what every database-backed app reports at once when the shared cluster
// restarts; whether one is news depends on whether fog knows of an outage
// at the time (Processor.Outages), never on the error alone.
//
// It looks at every exception in the chain and at the message, because the
// connection error is often wrapped: Solid Queue's FinalizationError, or an
// app's own crash class, carries it in its message.
//
// An error that says the server answered and refused — out of connection
// slots, a bad password, a missing database — is never this: those are
// problems to fix whether or not anything restarted, and look alike only
// because Rails raises them under the same class.
func (e *Event) LostDatabase() bool {
	texts := make([]string, 0, 2*len(e.Exception.Values)+1)
	for _, v := range e.Exception.Values {
		texts = append(texts, v.Type, v.Value)
	}
	texts = append(texts, e.Message.Formatted)
	all := strings.Join(texts, "\n")
	if refusedRe.MatchString(all) {
		return false
	}
	for _, v := range e.Exception.Values {
		if lostClasses[v.Type] {
			return true
		}
	}
	return lostRe.MatchString(all)
}

// lostClasses are the exception classes that mean the connection itself
// failed. ActiveRecord::ConnectionNotEstablished is also what a refusal
// (refusedRe) is raised as, which is why refusals are ruled out first.
var lostClasses = map[string]bool{
	"PG::ConnectionBad":                      true,
	"PG::UnableToSend":                       true,
	"PG::AdminShutdown":                      true,
	"PG::CannotConnectNow":                   true,
	"ActiveRecord::ConnectionNotEstablished": true,
	"ActiveRecord::ConnectionFailed":         true,
	"ActiveRecord::DatabaseConnectionError":  true,
}

// lostRe finds the same failures in text: a wrapped class's name, or the
// server's and libpq's own words, for clients that raise something else.
var lostRe = regexp.MustCompile(`(?i)` +
	`PG::(ConnectionBad|UnableToSend|AdminShutdown|CannotConnectNow)\b` +
	`|ActiveRecord::(ConnectionNotEstablished|ConnectionFailed|DatabaseConnectionError)\b` +
	`|the database system is (shutting down|starting up|not yet accepting connections|in recovery mode)` +
	`|terminating connection due to administrator command` +
	`|server closed the connection unexpectedly` +
	`|issue connecting with your hostname: fog-postgres` +
	`|could not translate host name "fog-postgres"` +
	`|connection to server at "[^"]*", port 5432 failed: (Connection refused|No route to host|timeout expired)`)

// refusedRe is the server answering and saying no. Never an outage.
var refusedRe = regexp.MustCompile(`(?i)` +
	`remaining connection slots are reserved` +
	`|too many connections` +
	`|password authentication failed` +
	`|no pg_hba\.conf entry` +
	`|database "[^"]*" does not exist` +
	`|role "[^"]*" does not exist` +
	`|permission denied`)
