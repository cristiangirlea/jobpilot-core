package store

import (
	"regexp"
	"slices"
	"strings"
)

// The timeline shows no text from outside: what an import, a file name, a
// form's question or an error says may hold a sign-in link or a code. A reason
// is one of JobPilot's own sentences, and evidence is named by its kind.

// ownNotices are the sentences that take an approval back.
var ownNotices = []string{ApprovalWithdrawnNotice, CVWithdrawnNotice, CVDeletedNotice, CVChoiceNotice, CVOldFactsNotice, cvDeletedReplaced, CVUnbackedNotice,
	AnswerWithdrawnNotice, ProfileAnswerNotice, SimilarAnswerNotice, SelectionsNotice, factsDuringNotice, factsWithdrawnNotice, CorrectionWithdrawnNotice}

// changedSinceApproval stands for a refusal that names an answer or a posting.
const changedSinceApproval = "Something this application carries or its posting no longer was as you approved it, so nothing was sent."

// refusalReason is why an entry was not taken for sending.
func refusalReason(refusal string) string {
	if slices.Contains([]string{SendAttemptedBefore, SendUnverified}, refusal) {
		return refusal
	}
	return changedSinceApproval
}

const sendStoppedReason = "Sending was stopped before anything reached the employer"

// quoted is what %q writes: the sender puts nothing from outside into its
// reasons any other way, except after sendStoppedReason.
var quoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// sendReason is the sender's own reason without what it quotes from the form.
func sendReason(reason string) string {
	if strings.HasPrefix(reason, sendStoppedReason) {
		return sendStoppedReason + "."
	}
	return quoted.ReplaceAllString(reason, "“…”")
}
