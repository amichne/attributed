package provenance

import (
	"errors"
	"math/rand/v2"
	"time"

	"github.com/amichne/attributed/internal/gitcmd"
)

const (
	// pushMaxAttempts bounds the pushes of one PushNotes call. Of the clones
	// that push at the same time one always wins, so this many clones all
	// get through even when each round lets only one of them pass.
	pushMaxAttempts = 12
	// pushFirstWait and pushLongestWait bound the random wait before the
	// next attempt, which doubles so that many clones spread out.
	pushFirstWait   = 250 * time.Millisecond
	pushLongestWait = 4 * time.Second
)

// PushNotesOptions chooses where the notes go.
type PushNotesOptions struct {
	// Remote is the name or URL to fetch from and push to.
	Remote string
	Target gitcmd.RemoteNotes
	// Wait sleeps between attempts. It defaults to time.Sleep.
	Wait func(time.Duration)
}

// PushNotes merges the remote's attribution notes into the local ones and
// pushes the result without forcing. When another clone pushes between the
// two steps, the remote refuses the push, and PushNotes starts over. Any other
// failure, such as a conflict or a refused ref, returns at once.
func PushNotes(repo *gitcmd.Repo, options PushNotesOptions) (FetchNotesResult, error) {
	wait := options.Wait
	if wait == nil {
		wait = time.Sleep
	}
	result := FetchNotesResult{Remote: options.Remote}
	longest := pushFirstWait
	for attempt := 1; ; attempt++ {
		err := fetchEveryNotes(repo, &result)
		if err != nil && !errors.Is(err, gitcmd.ErrNoRemoteNotes) {
			return result, err
		}
		_, err = repo.PushNotes(options.Remote, options.Target)
		result.Pushed = err == nil
		if !errors.Is(err, gitcmd.ErrNotesMoved) || attempt == pushMaxAttempts {
			return result, err
		}
		wait(rand.N(longest))
		longest = min(2*longest, pushLongestWait)
	}
}
