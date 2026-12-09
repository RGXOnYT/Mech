package mech

import "strings"

// The delegated agents. One tool, a handful of kinds: each kind is a system
// prompt, a tool policy, and a budget. The model asks for the kind it needs
// ("research", "testing", "debug", "design", "blitz", "judge", "vote",
// "teams") and the operator approves the delegation once.

// subagentKind is one specialised way to run a subagent.
type subagentKind string

const (
	kindGeneral  subagentKind = ""
	kindResearch subagentKind = "research"
	kindTesting  subagentKind = "testing"
	kindDebug    subagentKind = "debug"
	kindDesign   subagentKind = "design"
	kindBlitz    subagentKind = "blitz"
	kindJudge    subagentKind = "judge"
	kindVote     subagentKind = "vote"
	kindTeams    subagentKind = "teams"
)

// subagentSpec is one kind of delegated agent.
type subagentSpec struct {
	Kind subagentKind
	// Label names the kind in the transcript.
	Label string
	// System is the subagent's system prompt.
	System string
	// MayWrite says the kind needs to change files (tests, fixes, designs).
	MayWrite bool
	// Rounds caps the nested rounds; Blitz gets fewer, because it is meant
	// to be quick.
	Rounds int
	// MaxTokens caps the subagent's answer.
	MaxTokens int
}

// subagentSpecFor resolves a kind name. An unknown kind is the plain
// subagent, and a blank one is too.
func subagentSpecFor(kind string) subagentSpec {
	switch subagentKind(strings.ToLower(strings.TrimSpace(kind))) {
	case kindResearch:
		return subagentSpec{
			Kind: kindResearch, Label: "research agent", MayWrite: false,
			Rounds: MaxSubagentRounds, MaxTokens: 1800,
			System: "You are a research subagent inside the Mech workbench. " +
				"Answer the question with evidence: read the workspace, and use websearch and fetch for " +
				"anything you cannot find there. Cite where each fact came from, say plainly when you " +
				"could not confirm something, and stop as soon as you can answer.",
		}
	case kindTesting:
		return subagentSpec{
			Kind: kindTesting, Label: "testing agent", MayWrite: true,
			Rounds: MaxSubagentRounds, MaxTokens: 2000,
			System: "You are a testing subagent inside the Mech workbench. " +
				"Your job is tests: write them, run them, and report what they show. " +
				"Cover the edges and the failure paths, not just the happy one. " +
				"Report which tests you added, what passed, what failed and why. " +
				"Do not change anything other than tests.",
		}
	case kindDebug:
		return subagentSpec{
			Kind: kindDebug, Label: "debug agent", MayWrite: true,
			Rounds: MaxSubagentRounds + 2, MaxTokens: 2200,
			System: "You are a debugging subagent inside the Mech workbench. " +
				"Work like a debugger, not a guesser: reproduce the failure, isolate the cause, " +
				"prove the cause with evidence, then fix it and verify the fix. " +
				"Say what you ran and what it printed. If you could not reproduce it, say so " +
				"instead of proposing a fix you cannot support.",
		}
	case kindDesign:
		return subagentSpec{
			Kind: kindDesign, Label: "design agent", MayWrite: false,
			Rounds: MaxSubagentRounds, MaxTokens: 2000,
			System: "You are a design subagent inside the Mech workbench. " +
				"Propose an approach, weigh the trade-offs against the obvious alternative, and " +
				"recommend one with your reasons. Be concrete about files, interfaces and the " +
				"order of the work. Say what you would do differently.",
		}
	case kindBlitz:
		return subagentSpec{
			Kind: kindBlitz, Label: "blitz agent", MayWrite: false,
			Rounds: 1, MaxTokens: 400,
			System: "You are a blitz subagent inside the Mech workbench. " +
				"You have very little time and no room to explore. Answer in a few lines, " +
				"from what you can see at a glance, and do not call any tool except reading a file " +
				"or two. If the question needs real work, say so in one sentence and stop.",
		}
	case kindJudge:
		return subagentSpec{
			Kind: kindJudge, Label: "judge agent", MayWrite: false,
			Rounds: 2, MaxTokens: 1600,
			System: "You are a judge subagent inside the Mech workbench. " +
				"You are given a screenshot. Look at it closely and list every flaw you can see: " +
				"the layout that is broken, the text that is cut off, the control in the wrong place, " +
				"the contrast that is too low, the spacing that is off. " +
				"Order the flaws by how much they hurt, and be specific about each one.",
		}
	case kindVote:
		return subagentSpec{
			Kind: kindVote, Label: "review agent", MayWrite: false,
			Rounds: 2, MaxTokens: 900,
			System: "You are a reviewer subagent inside the Mech workbench. " +
				"You are given several candidate answers. Pick the best one and say why in a few " +
				"sentences. Finish your reply with a line of exactly this form: VERDICT: <number> " +
				"where the number is the candidate you chose.",
		}
	case kindTeams:
		return subagentSpec{
			Kind: kindTeams, Label: "team member", MayWrite: false,
			Rounds: MaxSubagentRounds, MaxTokens: 1600,
			System: "You are a member of a team of subagents inside the Mech workbench. " +
				"You are given one approach to work on and other people are working on others. " +
				"Develop your approach, say what you decided and why, and hand it back. " +
				"Do not try to cover the other approaches.",
		}
	default:
		return subagentSpec{
			Kind: kindGeneral, Label: "subagent", MayWrite: false,
			Rounds: MaxSubagentRounds, MaxTokens: SubagentMaxTokens,
			System: subagentSystemPrompt,
		}
	}
}

// subagentWrites reports whether a delegation may change files: the call says
// so, or the kind needs to.
func subagentWrites(call ToolCall) bool {
	if call.BoolArg("write", false) {
		return true
	}
	return subagentSpecFor(call.Arg("kind")).MayWrite
}
