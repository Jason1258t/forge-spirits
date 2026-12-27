package taskservice

import (
	"context"
	"time"
)

// WorkspaceEditor is optional. Version protects changes that leave the execution revision intact.
type WorkspaceEditor interface {
	Amend(context.Context, Write, Key, uint64, Edit) (Task, error)
}

// OrderResolver belongs to the project worker, never the interactive editor.
type OrderResolver interface {
	ResolveOrder(context.Context, Write, Key, uint64, OrderResult) (Task, error)
}

type Feature struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Branch   string `json:"branch"`
	Policy   string `json:"policy"`
	Position int    `json:"position"`
	Size     int    `json:"size"`
}
type Item struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Checked  bool   `json:"checked"`
	Evidence string `json:"evidence"`
}
type Document struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Stages []string `json:"stages"`
}
type Details struct {
	Kind        string     `json:"kind"`
	Area        string     `json:"area"`
	Priority    int        `json:"priority"`
	Assignee    string     `json:"assignee"`
	Due         string     `json:"due"`
	Branch      string     `json:"branch"`
	Repository  string     `json:"repository"`
	SourceURL   string     `json:"sourceUrl"`
	Constraints string     `json:"constraints"`
	Autonomous  *bool      `json:"autonomous"`
	Tags        []string   `json:"tags"`
	Related     []string   `json:"related"`
	Checklist   []Item     `json:"checklist"`
	Documents   []Document `json:"documents"`
	PlanID      string     `json:"planId"`
	Feature     *Feature   `json:"feature"`
	Orders      []string   `json:"orders"`
}
type Attachment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Purpose   string `json:"purpose"`
	MediaType string `json:"mediaType"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
}
type Note struct {
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	OrderID      string `json:"orderId"`
	AttemptID    string `json:"attemptId"`
	DocumentID   string `json:"documentId"`
	AttachmentID string `json:"attachmentId"`
	Evidence     string `json:"evidence"`
}
type Entry struct {
	Note
	Sequence uint64    `json:"sequence"`
	Actor    string    `json:"actor"`
	At       time.Time `json:"at"`
}
type Edition struct {
	Document
	Version uint64    `json:"version"`
	Actor   string    `json:"actor"`
	At      time.Time `json:"at"`
}
type Mark struct {
	Item
	Actor   string    `json:"actor"`
	At      time.Time `json:"at"`
	Removed bool      `json:"removed"`
}
type Implementation struct {
	InputAttemptID  string `json:"inputAttemptId,omitempty"`
	InputGeneration uint64 `json:"inputGeneration,omitempty"`
	InputRevision   uint64 `json:"inputRevision,omitempty"`
	Authority       string `json:"authority"`
	ProjectID       string `json:"projectId"`
	TaskID          string `json:"taskId"`
	AttemptID       string `json:"attemptId"`
	WorkerID        string `json:"workerId"`
	Generation      uint64 `json:"generation"`
	Revision        uint64 `json:"revision"`
	Base            string `json:"base"`
	Commit          string `json:"commit"`
	Tree            string `json:"tree"`
	SHA256          string `json:"sha256"`
	Verification    string `json:"verification"`
	ReportID        string `json:"reportId"`
	PlanID          string `json:"planId"`
	PlanVersion     uint64 `json:"planVersion"`
}
type OrderResult struct {
	ID             string `json:"id"`
	AttemptID      string `json:"attemptId"`
	Commit         string `json:"commit"`
	OperationID    string `json:"operationId"`
	Environment    string `json:"environment"`
	ArtifactSHA256 string `json:"artifactSHA256"`
	Tip            string `json:"tip"`
	Evidence       string `json:"evidence"`
}
type Workspace struct {
	Version        uint64          `json:"version"`
	Number         string          `json:"number"`
	Author         string          `json:"author"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	Details        Details         `json:"details"`
	History        []Edition       `json:"history"`
	Marks          []Mark          `json:"marks"`
	Journal        []Entry         `json:"journal"`
	Attachments    []Attachment    `json:"attachments"`
	Implementation *Implementation `json:"implementation"`
	Receipts       []OrderResult   `json:"receipts"`
	Deployment     *OrderResult    `json:"deployment,omitempty"`
	Archived       bool            `json:"archived"`
}
type Edit struct {
	Attachments []Attachment `json:"attachments,omitempty"`
	DetachIDs   []string     `json:"detachIds,omitempty"`
	Version     uint64       `json:"version"`
	Fields      *Fields      `json:"fields"`
	Details     *Details     `json:"details"`
	Note        *Note        `json:"note"`
	Attachment  *Attachment  `json:"attachment"`
	Detach      string       `json:"detach"`
	Cancel      bool         `json:"cancel"`
	Revoke      bool         `json:"revoke"`
}

// WorkspaceCreator starts a journal with the authenticated creator, atomically
// with the new card. Legacy editors can still implement only Editor.Create.
type WorkspaceCreator interface {
	CreateWithWorkspace(context.Context, Write, string, Fields) (Task, error)
}

// FullCreator commits all execution inputs, including private file links,
// in the same transaction that makes a new pending card visible.
type FullCreator interface {
	CreateFull(context.Context, Write, string, Edit) (Task, error)
}

// WorkspaceLookup retrieves an editor receipt without creating or changing a
// card. An empty task ID and revision zero identify CreateFull, otherwise Amend.
type WorkspaceLookup interface {
	LookupWorkspace(context.Context, Write, Key, uint64, Edit) (Task, error)
}
