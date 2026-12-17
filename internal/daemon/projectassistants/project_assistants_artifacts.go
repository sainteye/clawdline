package projectassistants

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

type paEncodedOutput struct {
	outcomeUnknown bool
	body           []byte
	check          func(context.Context) error
}

func (h *projectAssistantHTTP) readOutput(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id", "conversation_id", "message_id", "id", "artifact_id", "offset")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	offset, err := paHTTPNumber(q, "offset")
	if err != nil {
		return nil, err
	}
	if (q.Get("artifact_id") == "") == (q.Get("id") == "") || q.Get("conversation_id") == "" || q.Get("artifact_id") == "" && q.Get("message_id") == "" {
		return nil, paHTTPFailure(pa.Invalid, "output_scope")
	}
	result, err := h.options.Service.Output(r.Context(), key, q.Get("conversation_id"), q.Get("message_id"), q.Get("id"), q.Get("artifact_id"))
	if err != nil {
		return nil, err
	}
	blobKey := result.BlobKey
	if blobKey.BotID == "" {
		blobKey = key
	}
	data, err := h.options.Outputs.Chunk(r.Context(), blobKey, result.Output, offset)
	if err != nil {
		return nil, err
	}
	source, err := paWireSourceStatus(result.Source)
	if err != nil {
		return nil, err
	}
	response := contract.ProjectAssistantOutputResponse{ContractVersion: pa.ContractVersion, Key: pahttp.WireBotKey(key), ConversationID: q.Get("conversation_id"), MessageID: result.MessageID, Output: paWireOutput(result.Output), Offset: offset, Data: base64.StdEncoding.EncodeToString(data), Source: source}
	body, err := json.Marshal(response)
	if err != nil {
		return nil, err
	}
	size, err := cloudops.ProjectAssistantReadReplySize("read:"+strings.Repeat("<", 128), http.StatusOK, body)
	if err != nil {
		return nil, err
	}
	if size > cloudops.ReadPlaintextBytesLimit {
		return nil, paHTTPFailure(pa.CapacityFull, "output_reply_bytes")
	}
	return paEncodedOutput{body: body, check: result.Check}, nil
}

func paValidSHA256Hex(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (h *projectAssistantHTTP) artifactMediaSplit(ctx context.Context, key pa.BotKey, out pa.Output) (projectassistantstore.ArtifactMediaSplit, error) {
	if split, ok := h.options.ArtifactCache.Get(out.SHA256); ok {
		return split, nil
	}
	raw, err := h.options.Outputs.ReadAll(ctx, key, out)
	if err != nil {
		return projectassistantstore.ArtifactMediaSplit{}, err
	}
	split := projectassistantstore.SplitArtifactMedia(raw)
	h.options.ArtifactCache.Put(out.SHA256, split)
	return split, nil
}

func paBinaryOutputMediaType(out pa.Output, data []byte) string {
	if out.ArtifactID != "" {
		return "text/html; charset=utf-8"
	}
	detected := http.DetectContentType(data)
	switch detected {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf":
		return detected
	default:
		return "application/octet-stream"
	}
}

func (h *projectAssistantHTTP) readOutputRaw(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id", "conversation_id", "message_id", "id", "artifact_id")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	if (q.Get("artifact_id") == "") == (q.Get("id") == "") || q.Get("conversation_id") == "" || q.Get("artifact_id") == "" && q.Get("message_id") == "" {
		return nil, paHTTPFailure(pa.Invalid, "output_scope")
	}
	result, err := h.options.Service.Output(r.Context(), key, q.Get("conversation_id"), q.Get("message_id"), q.Get("id"), q.Get("artifact_id"))
	if err != nil {
		return nil, err
	}
	data, err := h.options.Outputs.ReadAll(r.Context(), key, result.Output)
	if err != nil {
		return nil, err
	}
	meta, err := json.Marshal(paWireOutput(result.Output))
	if err != nil {
		return nil, err
	}
	return paBinaryOutput{
		mediaType: paBinaryOutputMediaType(result.Output, data),
		data:      data,
		headers: map[string]string{
			"X-Clawdline-Output-Meta": base64.StdEncoding.EncodeToString(meta),
			"X-Clawdline-Message-Id":  result.MessageID,
		},
		immutable: q.Get("artifact_id") == "",
		check:     result.Check,
	}, nil
}

type paOutputThumbResponse struct {
	ContractVersion string                                `json:"contract_version"`
	Key             contract.ProjectAssistantBotKey       `json:"key"`
	ConversationID  string                                `json:"conversation_id"`
	MessageID       string                                `json:"message_id"`
	ID              string                                `json:"id"`
	Kind            string                                `json:"kind"`
	SHA256          string                                `json:"sha256"`
	MediaType       string                                `json:"media_type"`
	Width           int                                   `json:"width"`
	Height          int                                   `json:"height"`
	Bytes           int64                                 `json:"bytes"`
	Data            string                                `json:"data"`
	Source          contract.ProjectAssistantSourceStatus `json:"source"`
}

func (h *projectAssistantHTTP) readOutputThumb(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id", "conversation_id", "message_id", "id", "kind")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	kind := q.Get("kind")
	convID, msgID, id := q.Get("conversation_id"), q.Get("message_id"), q.Get("id")
	if convID == "" || msgID == "" || id == "" || (kind != "output" && kind != "input") {
		return nil, paHTTPFailure(pa.Invalid, "thumb_scope")
	}
	var (
		raw        []byte
		digest     string
		cacheKey   string
		sourceStat pa.SourceStatus
		check      func(context.Context) error
	)
	if kind == "output" {
		result, err := h.options.Service.Output(r.Context(), key, convID, msgID, id, "")
		if err != nil {
			return nil, err
		}
		if result.Output.ArtifactID != "" || result.Output.Bytes <= 0 || result.Output.Bytes > pa.MaxInlineImageBytes {
			return nil, paHTTPFailure(pa.Invalid, "thumb_output")
		}
		raw, err = h.options.Outputs.ReadAll(r.Context(), key, result.Output)
		if err != nil {
			return nil, err
		}
		digest = result.Output.SHA256
		cacheKey = "pa-out:" + digest
		sourceStat = result.Source
		check = result.Check
	} else {
		if !pa.ValidUploadID(id) {
			return nil, paHTTPFailure(pa.Invalid, "thumb_input")
		}
		result, err := h.options.Service.Input(r.Context(), key, convID, msgID, id)
		if err != nil {
			return nil, err
		}
		if result.File.Bytes <= 0 || result.File.Bytes > pa.MaxInlineImageBytes {
			return nil, paHTTPFailure(pa.Invalid, "thumb_input")
		}
		raw, err = h.options.Inputs.ReadAll(r.Context(), result.Fence, result.File)
		if err != nil {
			return nil, err
		}
		digest = result.File.SHA256
		cacheKey = "pa-in:" + digest
		sourceStat = result.Source
		check = result.Check
	}
	thumb, err := h.options.Thumbs.Get(cacheKey, raw)
	if err != nil {
		return nil, paHTTPFailure(pa.Invalid, "thumb_decode")
	}
	if strings.TrimSpace(r.Header.Get("Accept")) == "image/jpeg" {
		return paBinaryOutput{
			mediaType: "image/jpeg",
			data:      thumb.JPEG,
			immutable: true,
			check:     check,
		}, nil
	}
	source, err := paWireSourceStatus(sourceStat)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(paOutputThumbResponse{
		ContractVersion: pa.ContractVersion,
		Key:             pahttp.WireBotKey(key),
		ConversationID:  convID,
		MessageID:       msgID,
		ID:              id,
		Kind:            kind,
		SHA256:          digest,
		MediaType:       "image/jpeg",
		Width:           thumb.Width,
		Height:          thumb.Height,
		Bytes:           int64(len(thumb.JPEG)),
		Data:            base64.StdEncoding.EncodeToString(thumb.JPEG),
		Source:          source,
	})
	if err != nil {
		return nil, err
	}
	size, err := cloudops.ProjectAssistantReadReplySize("read:"+strings.Repeat("<", 128), http.StatusOK, body)
	if err != nil {
		return nil, err
	}
	if size > cloudops.ReadPlaintextBytesLimit {
		return nil, paHTTPFailure(pa.CapacityFull, "thumb_reply_bytes")
	}
	return paEncodedOutput{body: body, check: check}, nil
}

type paArtifactViewResponse struct {
	ContractVersion string                                    `json:"contract_version"`
	Key             contract.ProjectAssistantBotKey           `json:"key"`
	ConversationID  string                                    `json:"conversation_id"`
	MessageID       string                                    `json:"message_id"`
	Output          contract.ProjectAssistantOutput           `json:"output"`
	HTML            string                                    `json:"html"`
	Assets          []projectassistantstore.ArtifactAssetMeta `json:"assets"`
	Source          contract.ProjectAssistantSourceStatus     `json:"source"`
}

func (h *projectAssistantHTTP) readArtifactView(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id", "conversation_id", "message_id", "artifact_id")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	convID, artifactID := q.Get("conversation_id"), q.Get("artifact_id")
	if convID == "" || artifactID == "" {
		return nil, paHTTPFailure(pa.Invalid, "artifact_scope")
	}
	result, err := h.options.Service.Output(r.Context(), key, convID, q.Get("message_id"), "", artifactID)
	if err != nil {
		return nil, err
	}
	split, err := h.artifactMediaSplit(r.Context(), key, result.Output)
	if err != nil {
		return nil, err
	}
	source, err := paWireSourceStatus(result.Source)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(paArtifactViewResponse{
		ContractVersion: pa.ContractVersion,
		Key:             pahttp.WireBotKey(key),
		ConversationID:  convID,
		MessageID:       result.MessageID,
		Output:          paWireOutput(result.Output),
		HTML:            split.ShellHTML,
		Assets:          split.Assets,
		Source:          source,
	})
	if err != nil {
		return nil, err
	}
	size, err := cloudops.ProjectAssistantReadReplySize("read:"+strings.Repeat("<", 128), http.StatusOK, body)
	if err != nil {
		return nil, err
	}
	if size > cloudops.ReadPlaintextBytesLimit {
		return nil, paHTTPFailure(pa.CapacityFull, "artifact_view_bytes")
	}
	return paEncodedOutput{body: body, check: result.Check}, nil
}

type paArtifactAssetResponse struct {
	ContractVersion string                                `json:"contract_version"`
	Key             contract.ProjectAssistantBotKey       `json:"key"`
	ConversationID  string                                `json:"conversation_id"`
	MessageID       string                                `json:"message_id"`
	OutputSHA256    string                                `json:"output_sha256"`
	AssetSHA256     string                                `json:"asset_sha256"`
	MediaType       string                                `json:"media_type"`
	Variant         string                                `json:"variant"`
	Bytes           int64                                 `json:"bytes"`
	Data            string                                `json:"data"`
	Source          contract.ProjectAssistantSourceStatus `json:"source"`
}

func (h *projectAssistantHTTP) readArtifactAsset(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id", "conversation_id", "message_id", "artifact_id", "output_sha256", "asset_sha256", "variant")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	convID, artifactID := q.Get("conversation_id"), q.Get("artifact_id")
	outSHA, assetSHA, variant := q.Get("output_sha256"), q.Get("asset_sha256"), q.Get("variant")
	if convID == "" || artifactID == "" || !paValidSHA256Hex(outSHA) || !paValidSHA256Hex(assetSHA) || (variant != "preview" && variant != "full") {
		return nil, paHTTPFailure(pa.Invalid, "artifact_asset_scope")
	}
	result, err := h.options.Service.Output(r.Context(), key, convID, q.Get("message_id"), "", artifactID)
	if err != nil {
		return nil, err
	}
	if result.Output.SHA256 != outSHA {
		return nil, paHTTPFailure(pa.StaleVersion, "artifact_output_changed")
	}
	split, err := h.artifactMediaSplit(r.Context(), key, result.Output)
	if err != nil {
		return nil, err
	}
	asset, ok := split.BySHA256[assetSHA]
	if !ok {
		return nil, paHTTPFailure(pa.NotFound, "artifact_asset")
	}
	data := asset.Data
	mediaType := asset.MediaType
	actualVariant := "full"
	if variant == "preview" && len(asset.Data) > 120<<10 {
		if preview, e := h.options.Thumbs.GetEdge("pa-art-preview:"+assetSHA, asset.Data, pa.MaxArtifactPreviewEdge); e == nil && len(preview.JPEG) < len(asset.Data) {
			data = preview.JPEG
			mediaType = "image/jpeg"
			actualVariant = "preview"
		}
	}
	if strings.TrimSpace(r.Header.Get("Accept")) == "application/octet-stream" {
		return paBinaryOutput{
			mediaType: mediaType,
			data:      data,
			headers: map[string]string{
				"X-Clawdline-Asset-Variant": actualVariant,
			},
			immutable: true,
			check:     result.Check,
		}, nil
	}
	source, err := paWireSourceStatus(result.Source)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(paArtifactAssetResponse{
		ContractVersion: pa.ContractVersion,
		Key:             pahttp.WireBotKey(key),
		ConversationID:  convID,
		MessageID:       result.MessageID,
		OutputSHA256:    outSHA,
		AssetSHA256:     assetSHA,
		MediaType:       mediaType,
		Variant:         actualVariant,
		Bytes:           int64(len(data)),
		Data:            base64.StdEncoding.EncodeToString(data),
		Source:          source,
	})
	if err != nil {
		return nil, err
	}
	size, err := cloudops.ProjectAssistantReadReplySize("read:"+strings.Repeat("<", 128), http.StatusOK, body)
	if err != nil {
		return nil, err
	}
	if size > cloudops.ReadPlaintextBytesLimit {
		return nil, paHTTPFailure(pa.CapacityFull, "artifact_asset_bytes")
	}
	return paEncodedOutput{body: body, check: result.Check}, nil
}

func (h *projectAssistantHTTP) renameArtifact(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	q, err := paDecodeHTTP[contract.ProjectAssistantRenameArtifactRequest](w, r)
	if err != nil {
		return nil, err
	}
	if q.ArtifactID != route.offer {
		return nil, paHTTPFailure(pa.ScopeDenied, "artifact_id")
	}
	c, err := h.command(r, route, q.Command, pa.RenameArtifactOperation)
	if err != nil {
		return nil, err
	}
	fence, err := paHTTPFence(c, q.Fence)
	if err != nil {
		return nil, err
	}
	check, err := h.options.Service.HumanRoutinePublication(r.Context(), c.Key)
	if err != nil {
		return nil, err
	}
	receipt, err := h.options.Service.RenameArtifact(r.Context(), app.RenameArtifactRequest{Command: c, Fence: fence, ArtifactID: q.ArtifactID, ExpectedOutputID: q.ExpectedOutputID, ExpectedVersion: q.ExpectedVersion, Title: q.Title})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(contract.ProjectAssistantReceiptResponse{ContractVersion: pa.ContractVersion, Receipt: paWireReceipt(receipt)})
	return paEncodedOutput{body: body, check: check}, err
}
