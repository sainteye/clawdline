package projectassistant

func roomFirstResponders(members []RoomSpeaker, since []RoomEntry) []RoomSpeaker {
	if len(since) != 1 || since[0].PersonEpoch == 0 {
		return roomResponders(members, since)
	}
	assigned := make(map[BotKey]bool, len(since[0].PersonRecipients))
	for _, member := range since[0].PersonRecipients {
		assigned[member.Key] = true
	}
	var out []RoomSpeaker
	for _, speaker := range members {
		if assigned[speaker.Key] {
			out = append(out, speaker)
		}
	}
	return out
}

// RoomPersonRecipients resolves a new person entry against the active roster.
func RoomPersonRecipients(g Group, speakers []RoomSpeaker, entry RoomEntry) []GroupMember {
	recipients := make(map[BotKey]bool, len(speakers))
	for _, speaker := range roomResponders(speakers, []RoomEntry{entry}) {
		recipients[speaker.Key] = true
	}
	var out []GroupMember
	for _, member := range g.Members {
		if recipients[member.Key] {
			out = append(out, member)
		}
	}
	return out
}

func roomResponders(members []RoomSpeaker, since []RoomEntry) []RoomSpeaker {
	everyone := false
	for _, e := range since {
		everyone = everyone || namesEveryone(e.Text)
	}
	var named []RoomSpeaker
	seen := map[BotKey]bool{}
	for _, m := range members {
		for _, e := range since {
			if e.ReplyToAuthor == m.Key || namesSpeaker(e.Text, m.Name) {
				if !seen[m.Key] {
					seen[m.Key] = true
					named = append(named, m)
				}
				break
			}
		}
	}
	if everyone || len(named) == 0 {
		var unique []RoomSpeaker
		seenAll := map[BotKey]bool{}
		for _, m := range members {
			if !seenAll[m.Key] {
				seenAll[m.Key] = true
				unique = append(unique, m)
			}
		}
		return unique
	}
	return named
}
