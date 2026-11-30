package projectassistant

import "time"

// MaxLibraryPruneDays is the oldest age the person can name when deleting a
// Bot's Library files by age, about ten years.
const MaxLibraryPruneDays = 3650

// MaxLibraryPruneMessages bounds how many messages one Library deletion
// rewrites and announces, so one commit and its events stay small. The
// result counts what is left, and the person deletes again to continue.
const MaxLibraryPruneMessages = 500

// LibraryPruneOperation deletes a Bot's Library files older than N days.
const LibraryPruneOperation Operation = "library-prune"

// FilesDeleted announces a message whose files the person deleted, carrying
// the message with its files marked deleted.
const FilesDeleted EventKind = "files_deleted"

// ShownAttachments are the pictures not deleted from the Library.
func ShownAttachments(in []Attachment) []Attachment {
	out := make([]Attachment, 0, len(in))
	for _, a := range in {
		if !a.Deleted {
			out = append(out, a)
		}
	}
	return out
}

// ShownFiles are the input files not deleted from the Library.
func ShownFiles(in []InputFile) []InputFile {
	out := make([]InputFile, 0, len(in))
	for _, f := range in {
		if !f.Deleted {
			out = append(out, f)
		}
	}
	return out
}

// LibraryFileKind names which kind of stored bytes a message refers to.
type LibraryFileKind string

const (
	LibraryOutput  LibraryFileKind = "output"
	LibraryInput   LibraryFileKind = "input"
	LibraryPicture LibraryFileKind = "picture"
)

// LibraryFile is one reference from a message to bytes the Bot stores.
// Several references can name the same bytes: a picture is stored once by
// its digest however often it is sent.
type LibraryFile struct {
	Kind      LibraryFileKind
	MessageID string
	Fence     Fence
	At        time.Time
	Output    Output
	Input     InputFile
	Picture   Attachment
}

// Bytes is the size the message recorded for its file.
func (f LibraryFile) Bytes() int64 {
	switch f.Kind {
	case LibraryOutput:
		return f.Output.Bytes
	case LibraryInput:
		return f.Input.Bytes
	}
	return f.Picture.Bytes
}

// Deleted reports whether the person already deleted this reference.
func (f LibraryFile) Deleted() bool {
	switch f.Kind {
	case LibraryOutput:
		return f.Output.Deleted
	case LibraryInput:
		return f.Input.Deleted
	}
	return f.Picture.Deleted
}

// Stored names the bytes on disk, so references sharing them compare equal.
func (f LibraryFile) Stored() string {
	switch f.Kind {
	case LibraryOutput:
		if f.Output.SnapshotID != "" {
			return "output:" + f.Output.SnapshotID
		}
		return "output:" + f.Output.SHA256
	case LibraryInput:
		return "input:" + f.Input.ID
	}
	return "picture:" + f.Picture.ID
}

// MessageLibraryFiles lists the stored files one message refers to.
func MessageLibraryFiles(m Message) []LibraryFile {
	var out []LibraryFile
	if m.Output != nil {
		out = append(out, LibraryFile{Kind: LibraryOutput, MessageID: m.ID, Fence: m.Fence, At: m.At, Output: *m.Output})
	}
	for _, f := range m.Files {
		out = append(out, LibraryFile{Kind: LibraryInput, MessageID: m.ID, Fence: m.Fence, At: m.At, Input: f})
	}
	for _, a := range m.Attachments {
		out = append(out, LibraryFile{Kind: LibraryPicture, MessageID: m.ID, Fence: m.Fence, At: m.At, Picture: a})
	}
	return out
}

// DeleteLibraryFiles marks every file of m deleted and reports whether any
// mark changed. The message keeps naming its files so a card can say they
// were deleted; slices are copied so the caller's message is not changed.
func DeleteLibraryFiles(m Message) (Message, bool) {
	changed := false
	if m.Output != nil && !m.Output.Deleted {
		o := *m.Output
		o.Deleted = true
		m.Output = &o
		changed = true
	}
	if len(m.Files) != 0 {
		files := append([]InputFile(nil), m.Files...)
		for i := range files {
			if !files[i].Deleted {
				files[i].Deleted = true
				changed = true
			}
		}
		m.Files = files
	}
	if len(m.Attachments) != 0 {
		pictures := append([]Attachment(nil), m.Attachments...)
		for i := range pictures {
			if !pictures[i].Deleted {
				pictures[i].Deleted = true
				changed = true
			}
		}
		m.Attachments = pictures
	}
	return m, changed
}

// ValidLibraryPruneDays reports whether days is an age the person can name.
func ValidLibraryPruneDays(days int) bool {
	return days >= 1 && days <= MaxLibraryPruneDays
}
