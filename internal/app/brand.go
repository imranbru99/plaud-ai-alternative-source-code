// Package app contains the product modules.
package app

import "github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Faircopy", Tagline: "From a recording to a document you can stand behind",
	Description: "Faircopy turns finished recordings into transcripts and structured notes on your own server. Every line of a note leads back to the second where it was said.",
	Repo:        "https://github.com/imranbru99/plaud-ai-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "mic", Title: "Bring a recording or make one", Text: "Upload WAV, MP3, M4A, Ogg or WebM files. A broken connection only pauses the upload. Or record in the browser, with marks for the moments that matter."},
		{Icon: "play", Title: "A player that reads along", Text: "The transcript follows the sound word by word. Jump by clicking a word, change the speed, skip silence and correct what was misheard."},
		{Icon: "file", Title: "Notes with a source", Text: "Templates for interviews, lectures, sales calls and site visits collect what was said under your headings. Each line keeps the time it came from."},
		{Icon: "layers", Title: "Outline and map", Text: "See a note as a document or as a map of its headings. Print it, or export Markdown and SVG."},
		{Icon: "book", Title: "Your names and terms", Text: "A word list tells the speech service how names are spelled and repairs the ones it still gets wrong."},
		{Icon: "share", Title: "Links that end", Text: "Share a note with or without the sound. Every link has an end date and can be withdrawn at once."},
		{Icon: "shield", Title: "Private by default", Text: "A recording belongs to the person who made it. Not even the workspace owner sees it before it is shared."},
		{Icon: "clock", Title: "Rules for keeping", Text: "Delete the sound after a set number of days and keep the text, or delete both. Deleting removes every copy the app holds."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need a speech service?", A: "Only for automatic transcripts. You can connect any service with an OpenAI-compatible transcription address, including one on your own machine. Without it you type a transcript or import SRT, VTT or text. The player, marks, notes, search, exports and links work either way."},
		{Q: "Who can hear my recording?", A: "You. Colleagues, managers and the workspace owner see a recording only after you share it. Whoever runs the server can technically reach the files on its disk, as with any server."},
		{Q: "May I record a conversation?", A: "That depends on where you and the other people are. In some countries one person may agree for all, in others everybody has to, and in some cases recording is a crime. Faircopy asks how people agreed and keeps your answer with the recording. It does not give legal advice."},
		{Q: "Does it invent things in notes?", A: "Without a language model, notes quote sentences from the transcript. With a model, each line must name the place it came from, and lines without a valid place are left out. A model can still misread what was said, so check a note against the recording."},
		{Q: "Can it write medical notes?", A: "There is an empty form with headings that you fill in yourself. It is never filled automatically, and Faircopy gives no medical advice."},
		{Q: "How long may a recording be?", A: "Up to 24 hours and 1 GB for each file. Long recordings are cut into pieces for the speech service, and a failed piece is repeated alone."},
		{Q: "Is this the Plaud app?", A: "No. Faircopy is an independent project with its own code. It does not connect to Plaud devices or accounts."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Draft", Blurb: "For your own interviews and lectures.", Limits: map[string]int64{"minutes": 300, "fills": 30, "seats": 2, "storage": 1000}, Perks: []string{"300 transcribed minutes a month", "30 notes by a model a month", "1 GB for recordings", "2 seats"}},
		{Key: "team", Name: "Second reading", Blurb: "For teams that record every week.", Price: 1500, Limits: map[string]int64{"minutes": 6000, "fills": 1000, "seats": 20, "storage": 50000}, Perks: []string{"6,000 transcribed minutes a month", "1,000 notes by a model a month", "50 GB for recordings", "20 seats"}},
		{Key: "org", Name: "Final copy", Blurb: "For newsrooms, institutes and large offices.", Price: 7900, Limits: map[string]int64{"minutes": -1, "fills": -1, "seats": -1, "storage": -1}, Perks: []string{"Unlimited transcribed minutes", "Unlimited notes by a model", "Storage up to the size of your disk", "Unlimited seats"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/recordings", Label: "Recordings", Icon: "folder", Min: "viewer"}, {Href: "/app/record", Label: "Record", Icon: "mic", Min: "editor"}, {Href: "/app/notes", Label: "Notes", Icon: "file", Min: "viewer"}, {Href: "/app/search", Label: "Search", Icon: "search", Min: "viewer"}, {Href: "/app/shares", Label: "Links", Icon: "share", Min: "viewer"},
		{Href: "/app/templates", Label: "Templates", Icon: "layers", Min: "viewer"}, {Href: "/app/terms", Label: "Word list", Icon: "book", Min: "viewer"}, {Href: "/app/keeping", Label: "Keeping", Icon: "clock", Min: "viewer"}, {Href: "/app/speech", Label: "Speech service", Icon: "cpu", Min: "manager"},
	},
	Metrics: map[string]string{"minutes": "transcribed minutes", "fills": "notes by a model"},
	Post: platform.Post{Title: "Listen once, well", Summary: "How to turn an hour of talk into one page.",
		Body: "Nobody listens to a recording twice. So the first time has to be enough.\n\nCorrect names and special terms first, because every later step builds on them. Then mark three things only: what was decided, who does something and what stayed open. Leave out the order in which it was said. The reader wants to know the result and not the way the talk wandered.\n\nKeep the link back to the sound for sentences that somebody might dispute. In Faircopy a note can lead to the place in the recording where it was said."},
	About:     []string{"A recording is the easiest thing to make and the hardest to use. An hour of talk takes an hour to hear again, so most recordings are never opened twice.", "A fair copy is the clean version somebody writes out after the rough one. That is the job here: take the finished recording, get the words right, put them under headings that suit the occasion, and keep the way back to the sound, so that anybody can check it."},
	DocsIntro: "Send recordings, start transcripts, fetch subtitles and create notes through the REST API. A key sees what the person who created it can see.",
}
