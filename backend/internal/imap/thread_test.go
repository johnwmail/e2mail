package imap

import (
	"testing"
)

func TestSubjectKey(t *testing.T) {
	cases := map[string]string{
		"Re: Re: [tag] Fwd: Hello": "hello",
		"答复：部署問題":                  "部署問題",
		"RE(2): Meeting":           "meeting",
		"(no subject)":             "",
		"   ":                      "",
		"Plain subject":            "plain subject",
		"Fwd: Re: A":               "a",
	}
	for in, want := range cases {
		got := subjectKey(in)
		if got != want {
			t.Errorf("subjectKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeMsgID(t *testing.T) {
	got := normalizeMsgID(" <ABC@Example.com > ")
	if got != "abc@example.com" {
		t.Errorf("normalizeMsgID = %q", got)
	}
}

func TestParseReferencesHeader(t *testing.T) {
	raw := "References: <a@x> <b@y>\r\n\t<c@z>\r\nSubject: hi\r\n"
	refs := parseReferencesHeader(raw)
	if len(refs) != 3 || refs[0] != "a@x" || refs[1] != "b@y" || refs[2] != "c@z" {
		t.Fatalf("parseReferencesHeader = %v", refs)
	}
	if got := parseReferencesHeader("Subject: hi\r\n"); got != nil {
		t.Fatalf("no references should return nil, got %v", got)
	}
}

func TestGroupThreadsRefChain(t *testing.T) {
	inputs := []ThreadInput{
		{UID: 1, MessageID: "m1", Subject: "部署問題"},
		{UID: 2, MessageID: "m2", References: []string{"m1"}, Subject: "Re: 部署問題"},
		{UID: 3, MessageID: "m3", References: []string{"m1", "m2"}, Subject: "Re: Re: 部署問題"},
	}
	root := GroupThreads(inputs)
	if root[1] != root[2] || root[2] != root[3] {
		t.Fatalf("expected single thread, got roots %v", root)
	}
}

func TestGroupThreadsUnrelated(t *testing.T) {
	inputs := []ThreadInput{
		{UID: 1, MessageID: "a", Subject: "主題一"},
		{UID: 2, MessageID: "b", Subject: "主題二"},
	}
	root := GroupThreads(inputs)
	if root[1] == root[2] {
		t.Fatal("unrelated subjects must not merge")
	}
}

func TestGroupThreadsSubjectFallback(t *testing.T) {
	// 兩封都無 msgID/refs，同主題 → 併入一組
	inputs := []ThreadInput{
		{UID: 1, Subject: "Meeting notes"},
		{UID: 2, Subject: "Re: meeting notes"},
	}
	root := GroupThreads(inputs)
	if root[1] != root[2] {
		t.Fatalf("subject fallback failed: %v", root)
	}
}

func TestGroupThreadsCycle(t *testing.T) {
	// 循環引用唔應該 panic，併一組
	inputs := []ThreadInput{
		{UID: 1, MessageID: "x", References: []string{"y"}},
		{UID: 2, MessageID: "y", References: []string{"x"}},
	}
	root := GroupThreads(inputs)
	if root[1] != root[2] {
		t.Fatalf("cycle should form one group, got %v", root)
	}
}

func TestGroupThreadsNoSubjectNotMerged(t *testing.T) {
	inputs := []ThreadInput{
		{UID: 1, MessageID: "a", Subject: "(no subject)"},
		{UID: 2, MessageID: "b", Subject: ""},
	}
	root := GroupThreads(inputs)
	if root[1] == root[2] {
		t.Fatal("empty/no-subject messages must not merge by subject")
	}
}

func TestGroupThreadsInReplyTo(t *testing.T) {
	inputs := []ThreadInput{
		{UID: 1, MessageID: "root1"},
		{UID: 2, MessageID: "reply1", InReplyTo: "root1"},
	}
	root := GroupThreads(inputs)
	if root[1] != root[2] {
		t.Fatalf("InReplyTo link failed: %v", root)
	}
}

func TestUpdateThreadFlagsUpdatesCachedIndex(t *testing.T) {
	const owner, host, username, folder = "owner@example.com", "imap.example.com", "owner@example.com", "INBOX"
	key := threadCacheKey(owner, host, username, folder)
	entry := &threadEntry{index: &threadIndex{
		byUID: map[uint32]*threadNode{
			10: {uid: 10, summary: MessageSummary{UID: 10, Unread: true}},
			11: {uid: 11, summary: MessageSummary{UID: 11, Unread: false, Starred: true}},
		},
	}}
	threadIndexStore.Store(key, entry)
	t.Cleanup(func() { threadIndexStore.Delete(key) })

	UpdateThreadFlags(owner, host, username, folder, []uint32{10}, []string{`\Seen`}, "add")
	if entry.index.byUID[10].summary.Unread {
		t.Fatal("UID 10 should become read after \\Seen add")
	}

	UpdateThreadFlags(owner, host, username, folder, []uint32{10}, []string{`\Seen`}, "remove")
	if !entry.index.byUID[10].summary.Unread {
		t.Fatal("UID 10 should become unread after \\Seen remove")
	}

	UpdateThreadFlags(owner, host, username, folder, []uint32{11}, []string{`\Seen`}, "add")
	if entry.index.byUID[11].summary.Unread || !entry.index.byUID[11].summary.Starred {
		t.Fatal("UID 11 flags changed incorrectly after \\Seen add")
	}

	UpdateThreadFlags(owner, host, username, folder, []uint32{11}, []string{`\Flagged`}, "remove")
	if entry.index.byUID[11].summary.Starred {
		t.Fatal("UID 11 should become unstarred after \\Flagged remove")
	}

	UpdateThreadFlags(owner, host, username, folder, []uint32{10}, []string{`\Seen`}, "set")
	if entry.index.byUID[10].summary.Unread {
		t.Fatal("UID 10 should become read after \\Seen set")
	}
	UpdateThreadFlags(owner, host, username, folder, []uint32{10}, nil, "add")
	if entry.index.byUID[10].summary.Unread {
		t.Fatal("no-op flags update must keep unread false")
	}
}
