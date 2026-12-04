package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// SendWithPictures is `sendTerminal` with `images`: text, pictures, or both.
//
// Each picture arrives as a `data:` URL, is drawn and written out again as PNG
// (artifacts.Normalize) and saved in the drop cache. Into a Claude Code session
// each one is then lent to the pasteboard and pasted with Ctrl-V, so it arrives
// as `[Image #1]`. Codex also accepts image paste events. When the pasteboard
// path is unavailable, either assistant receives the durable picture path so
// it can still read the image. A picture that cannot be decoded is left out; a
// message none of whose pictures can be is refused.
//
// A nil error means the bytes reached the tty, as for Send. Files that never
// reached one are removed; the rest are kept for the program to read later.
func (a Actions) SendWithPictures(ctx context.Context, id, text string, images []string) (session.Session, error) {
	ctx = ports.Asked(ctx)
	if len(images) == 0 {
		return a.Send(ctx, id, text)
	}
	t := sendTimingOf(ctx)
	t.setImages(len(images))
	policy := artifacts.ProductionPolicy
	if len(images) > policy.MaxImagesPerMessage {
		return session.Session{}, Refusal{Code: "bad_request",
			Detail: fmt.Sprintf("one message carries at most %d pictures", policy.MaxImagesPerMessage)}
	}
	// Resolve the target once for both Remote Control and local terminal sends.
	findStart := time.Now()
	s, err := a.Find(ctx, id)
	t.addFind(findStart, string(s.Backend))
	if err != nil {
		return session.Session{}, err
	}
	// RC images use native content blocks and never touch the pasteboard.
	if s.Backend == session.BackendClaudeRemote {
		return a.sendRemotePictures(ctx, s, text, images, t)
	}
	if a.Pictures.Drops == nil {
		return session.Session{}, Refusal{Code: "pictures_unavailable",
			Detail: "this daemon was started without a place to keep pictures"}
	}
	if err := a.checkTodoProcess(s); err != nil {
		return s, err
	}
	hostStart := time.Now()
	h, err := a.host(ctx, s)
	t.addHost(hostStart)
	if err != nil {
		return session.Session{}, err
	}
	// Grok takes pictures only as native ACP image blocks. Without an owning
	// protocol host nothing is stored, typed or sent.
	var native ports.ProtocolPictureHost
	if s.Assistant == session.AssistantGrok {
		protocol, ok := h.(ports.ProtocolPictureHost)
		if !ok || !protocol.OwnsProtocol(s) {
			return s, beforeTheFirstByte(Refusal{Code: "provider_images_unsupported", Detail: "Image input is not available for Grok in this integration yet."})
		}
		native = protocol
	}
	imgStart := time.Now()
	imgRecorded := false
	recordImg := func() {
		if !imgRecorded {
			imgRecorded = true
			t.addImages(imgStart, len(images))
		}
	}
	defer recordImg()
	var paths []string
	for _, url := range images {
		raw, ok := artifacts.DecodeDataURL(url)
		if !ok {
			continue
		}
		pic, err := artifacts.Normalize(ctx, raw, policy)
		if err != nil {
			log.Printf("send: a picture was left out: %v", err)
			continue
		}
		if err := checkOperation(ctx); err != nil {
			a.Pictures.Drops.Discard(paths)
			return s, err
		}
		path, err := a.Pictures.Drops.Store(pic.Data, time.Now())
		if err != nil {
			log.Printf("send: a picture could not be kept: %v", err)
			continue
		}
		paths = append(paths, path)
	}
	recordImg()
	if len(paths) == 0 {
		return s, Refusal{Code: "bad_request", Detail: "None of those were images I could read."}
	}
	turnBefore := t.turnWait()
	writeStart := time.Now()
	if native != nil {
		err = a.sendNativePictures(ctx, s, native, text, paths)
		t.addWriteMinusTurn(writeStart, turnBefore)
		if err != nil {
			discardStart := time.Now()
			a.Pictures.Drops.Discard(paths)
			t.addImagesDuration(time.Since(discardStart))
			return s, err
		}
		return s, nil
	}
	err = a.deliverPictures(ctx, s, h, text, paths)
	t.addWriteMinusTurn(writeStart, turnBefore)
	if err != nil {
		discardStart := time.Now()
		a.Pictures.Drops.Discard(paths)
		t.addImagesDuration(time.Since(discardStart))
		return s, err
	}
	return s, nil
}

// sendNativePictures hands kept pictures to an owned protocol prompt. A
// refusal before the pipe write proves the model received nothing. An
// accepted message waiting behind a running turn keeps its files until sent.
func (a Actions) sendNativePictures(ctx context.Context, s session.Session, h ports.ProtocolPictureHost,
	text string, paths []string) error {
	err := h.SendProtocolPictures(ctx, s, text, paths, func() error { return checkOperation(ctx) })
	if err == nil {
		return nil
	}
	var large interface{ PicturesTooLarge() bool }
	if errors.As(err, &large) && large.PicturesTooLarge() {
		// No Cause of its own: beforeTheFirstByte then marks it with the bare
		// "nothing typed" cause the HTTP writer still translates.
		return beforeTheFirstByte(Refusal{Code: "pictures_too_large",
			Detail: "These pictures are too large to send together. Send fewer or smaller pictures in one message."})
	}
	var local interface{ BeforeWrite() bool }
	if errors.As(err, &local) && local.BeforeWrite() {
		return beforeTheFirstByte(sendRefusal(s, err))
	}
	return sendRefusal(s, err)
}

func (a Actions) sendRemotePictures(ctx context.Context, s session.Session, text string, images []string, t *SendTiming) (session.Session, error) {
	controls, ok := a.RemoteControl.(ports.ClaudeRemoteControls)
	person, _ := ctx.Value(remoteControlUserKey{}).(bool)
	if !ok || !person {
		return s, beforeTheFirstByte(Refusal{Code: "backend_unsupported", Detail: "Remote Control image submission is unavailable"})
	}
	if err := a.checkTodoProcess(s); err != nil {
		return s, err
	}
	turnStart := time.Now()
	release, err := a.turn(ctx, s)
	t.addTurn(turnStart)
	if err != nil {
		return s, err
	}
	defer release()
	var rcTiming ports.RemoteImageStageTiming
	writeStart := time.Now()
	err = controls.SendRemoteImages(ports.WithRemoteImageTiming(ctx, &rcTiming), s, text, images, func() error { return checkOperation(ctx) })
	if rcTiming.Measured {
		t.addImagesDuration(rcTiming.Prepare)
		t.addWriteDuration(rcTiming.Submit)
	} else {
		t.addWrite(writeStart)
	}
	if err != nil {
		return s, sendRefusal(s, err)
	}
	return s, nil
}
