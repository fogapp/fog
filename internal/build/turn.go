package build

import "context"

// maxBuilds is how many image builds run at once. A build is as wide as the
// machine: compilers and package managers start a worker per core. Five
// deploys at a time put an 8-core server at a load of 47, and each took
// three times as long as it does alone, the apps already running slowed with
// them. Two keep one long build from holding up every other deploy.
const maxBuilds = 2

var turns = make(chan struct{}, maxBuilds)

// Turn waits until a build may start, calling waiting first if it has to.
// The caller calls done when its build is over. The error is ctx's.
func Turn(ctx context.Context, waiting func()) (done func(), err error) {
	done = func() { <-turns }
	select {
	case turns <- struct{}{}:
		return done, nil
	default:
	}
	waiting()
	select {
	case turns <- struct{}{}:
		return done, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
