package transcript

// NoticeEntry projects a complete, validated notice from a user input row.
func NoticeEntry(raw string, at int64) (Entry, bool) {
	n, ok := decodeNotice(raw)
	if !ok {
		return Entry{}, false
	}
	return Entry{Kind: KindNotice, Text: n.Body, At: at, Notice: n}, true
}
