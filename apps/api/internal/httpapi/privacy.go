package httpapi

import (
	"net/http"

	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/store"
)

type privacyRecipient struct {
	Name     string `json:"name"`
	Receives string `json:"receives"`
}

// privacy is what the public privacy page shows. An operator value nobody has
// set is "", for the page to say so.
func (s *Server) privacy(w http.ResponseWriter, r *http.Request) {
	others := s.Privacy.Recipients
	if others == nil {
		others = []string{}
	}
	write(w, 200, map[string]any{
		"operator":         s.Privacy.Operator,
		"contact":          s.Privacy.Contact,
		"retention":        s.Privacy.Retention,
		"backups":          s.Privacy.Backups,
		"minimum_age":      s.Privacy.MinimumAge,
		"stored":           store.AccountSections(),
		"recipients":       s.recipients(),
		"other_recipients": others,
	})
}

// aiReceives names every kind of draft that calls the AI client, and what goes with it.
const aiReceives = "What an AI needs to draft a cover letter, an answer, the summary of a tailored CV or a follow-up for you: your name and facts from your profile, such as your location, work history, skills and work authorization, with the job it is for and the question to answer. " +
	"A follow-up also takes along what you sent with the application: the text of your CV, your cover letter and your answers."

// recipients are those this server's own configuration sends data to, in
// words only: the page is public, so no address, path or model.
func (s *Server) recipients() []privacyRecipient {
	out := []privacyRecipient{}
	for _, ai := range s.AIRecipients {
		text := aiReceives
		if ai.Backup {
			text = "The same as the first AI provider, and only when that one fails."
		}
		text += " The text " + ai.Where + "."
		if s.rolesOn() {
			text += " Only admins' accounts use it."
		}
		out = append(out, privacyRecipient{ai.Name, text})
	}
	if s.Google != nil {
		out = append(out, privacyRecipient{"Google", "That you sign in here, if you choose to sign in with Google."})
	}
	if s.verificationRequired() {
		out = append(out, privacyRecipient{"The email service this server sends through", "Your email address, and the emails sent to it: links to finish signing up, confirm your address or reset your password, and a notice when someone tries to sign up with it."})
	}
	if s.Sender != nil {
		out = append(out, privacyRecipient{"The employers you apply to", "The application you approved: your answers, your cover letter and your CV, through the employer's own application form."})
	}
	out = append(out, privacyRecipient{"The sites of job postings", "Before you approve an application, this server opens a posting's public page and form, to read them and to check that it is still open. That tells the employer nothing about you beyond the address of the posting you pasted."})
	return append(out, privacyRecipient{"Job boards", "The search words of a discovery source, which can be a job title from an admin's profile. Nothing goes with them that says whose they are."})
}

// PrivacyWarning is what the log says at startup when other people can sign up
// here and the privacy page cannot tell them who runs the server.
func (s *Server) PrivacyWarning() string {
	if s.registrationMode() == config.RegistrationClosed || s.Privacy.Operator != "" && s.Privacy.Contact != "" {
		return ""
	}
	return "other people can sign up here, and the privacy page cannot tell them who runs this server or how to reach them: set PRIVACY_OPERATOR and PRIVACY_CONTACT"
}
