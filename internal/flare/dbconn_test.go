package flare

import "testing"

func TestLostDatabase(t *testing.T) {
	t.Parallel()
	chain := func(vals ...ExceptionValue) *Event { return &Event{Exception: ExceptionChain{Values: vals}} }
	ex := func(typ, val string) ExceptionValue { return ExceptionValue{Type: typ, Value: val} }

	cases := []struct {
		name string
		ev   *Event
		want bool
	}{
		// Seen across the fleet when fog-postgres restarted.
		{"refused", chain(
			ex("PG::ConnectionBad", `connection to server at "172.30.2.99", port 5432 failed: Connection refused`),
			ex("ActiveRecord::ConnectionNotEstablished", `connection to server at "172.30.2.99", port 5432 failed: Connection refused`)), true},
		{"name gone while the container was recreated", chain(
			ex("ActiveRecord::DatabaseConnectionError", "There is an issue connecting with your hostname: fog-postgres.")), true},
		{"shutting down", chain(
			ex("ActiveRecord::ConnectionNotEstablished", `connection to server at "172.30.4.68", port 5432 failed: FATAL:  the database system is shutting down`)), true},
		{"admin shutdown mid-query", chain(
			ex("ActiveRecord::ConnectionFailed", "PQconsumeInput() FATAL:  terminating connection due to administrator command")), true},
		{"wrapped by solid queue", chain(
			ex("SolidQueue::ClaimedExecution::FinalizationError", "Failed to finalize claimed execution 351960 (job 351941): ActiveRecord::DatabaseConnectionError: There is an issue connecting with your hostname: fog-postgres.")), true},
		{"wrapped by an app's own class", chain(
			ex("Understanding::Quiet::Crash", "ActiveRecord::ConnectionNotEstablished at /app/services/picture/observe.rb:81")), true},
		{"message only", &Event{Message: EventMessage{Formatted: "server closed the connection unexpectedly"}}, true},

		// The server answered: a real problem, whatever else is going on.
		{"out of slots", chain(
			ex("ActiveRecord::ConnectionNotEstablished", `connection to server at "172.30.0.100", port 5432 failed: FATAL:  remaining connection slots are reserved for roles with the SUPERUSER attribute`)), false},
		{"bad password", chain(
			ex("ActiveRecord::ConnectionNotEstablished", `connection to server at "fog-postgres" failed: FATAL:  password authentication failed for user "hub"`)), false},
		{"missing database", chain(
			ex("ActiveRecord::NoDatabaseError", `We could not find your database: hub_queue`),
			ex("ActiveRecord::ConnectionNotEstablished", `FATAL:  database "hub_queue" does not exist`)), false},
		// Not a connection at all.
		{"pool exhausted", chain(
			ex("ActiveRecord::ConnectionTimeoutError", "could not obtain a connection from the pool within 5.000 seconds")), false},
		{"query error", chain(ex("PG::UndefinedColumn", "column posts.slug does not exist")), false},
		{"other host refused", chain(ex("Errno::ECONNREFUSED", "Failed to open TCP connection to think:8080 (Connection refused)")), false},
	}
	for _, c := range cases {
		if got := c.ev.LostDatabase(); got != c.want {
			t.Errorf("%s: LostDatabase() = %v, want %v", c.name, got, c.want)
		}
	}
}
