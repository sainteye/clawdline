package cloudops

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
	"github.com/sainteye/clawdline/internal/domain/manifest"
)

// Daemon startup checks the catalog. Keeping construction out of package init
// lets contract-gen regenerate decoders when the compiled ones are stale.
var loadCatalog = sync.OnceValues(buildCatalog)

// VerifyCatalog builds and validates the relay dispatcher before serving requests.
func VerifyCatalog() error {
	_, err := loadCatalog()
	return err
}

func catalog() map[string]op {
	ops, err := loadCatalog()
	if err != nil {
		panic(err)
	}
	return ops
}

func buildCatalog() (map[string]op, error) {
	if _, err := manifest.Load(); err != nil {
		return nil, err
	}
	rows := manifest.CloudOperations()
	hooks := map[string]opHooks{"video": videoHooks}
	for _, overlay := range []map[string]opHooks{
		localCommandHooks, localReadHooks, peerHooks, publisherHooks,
		unavailableCommandHooks, workHooks, projectAssistantHooks(),
	} {
		for name, hook := range overlay {
			if _, exists := hooks[name]; exists {
				return nil, fmt.Errorf("cloudops: duplicate hooks for %s", name)
			}
			hooks[name] = hook
		}
	}

	ops := make(map[string]op, len(rows))
	for _, row := range rows {
		o := op{
			name: row.Op, read: row.Kind == cloudvocab.Read,
			readLevel: row.ReadLevel, writeGate: row.WriteGate, opHooks: hooks[row.Op],
		}
		delete(hooks, row.Op)
		_, generated := generatedDecoders[row.Op]
		if row.HandDecoded {
			if generated || o.decode == nil {
				return nil, fmt.Errorf("cloudops: %s needs exactly one hand-written decoder", row.Op)
			}
		} else {
			if !generated || o.decode != nil || o.route != nil {
				return nil, fmt.Errorf("cloudops: %s needs exactly one generated decoder and route declaration", row.Op)
			}
			routed := row.HTTPRoutePattern != ""
			if generatedUnrouted[row.Op] == routed {
				return nil, fmt.Errorf("cloudops: %s generated route disagrees with the operation manifest", row.Op)
			}
			o = withGeneratedDecoder(o, routed)
		}
		if (o.route != nil) != (row.HTTPRoutePattern != "") || operationImplemented(o) != row.Implemented {
			return nil, fmt.Errorf("cloudops: %s implementation disagrees with the operation manifest", row.Op)
		}
		ops[o.name] = o
	}
	for name := range hooks {
		return nil, fmt.Errorf("cloudops: hooks for %s have no operation manifest entry", name)
	}
	return ops, nil
}

// VerifyManifest compares the live dispatcher with the manifest and inspects
// every routed vocabulary example without invoking a handler. A caller can
// additionally check each request against the HTTP policy table.
func VerifyManifest(checkRoute func(manifest.CloudOperation, LocalRequest) error) error {
	ops, err := loadCatalog()
	if err != nil {
		return err
	}
	rows := manifest.CloudOperations()
	if len(ops) != len(rows) {
		return fmt.Errorf("cloudops: catalog has %d operations, manifest has %d", len(ops), len(rows))
	}
	vocabulary, err := cloudvocab.Operations()
	if err != nil {
		return err
	}
	for i, row := range rows {
		o, known := ops[row.Op]
		if !known || o.name != row.Op || o.read != (row.Kind == cloudvocab.Read) ||
			o.writeGate != row.WriteGate || o.readLevel != row.ReadLevel || operationImplemented(o) != row.Implemented {
			return fmt.Errorf("cloudops: catalog entry for %s disagrees with the operation manifest", row.Op)
		}
		if o.route == nil {
			continue
		}
		word := vocabulary[i]
		for _, shape := range word.Shapes {
			if err := verifyRouteExample(row, o, word, shape, checkRoute); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyRouteExample(row manifest.CloudOperation, o op, word cloudvocab.Operation, shape cloudvocab.Shape, checkRoute func(manifest.CloudOperation, LocalRequest) error) error {
	example := word.Example
	if shape.Example != nil {
		example = shape.Example
	}
	object := map[string]any{"type": row.Op}
	for _, field := range shape.Body {
		object[field] = example[field]
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return fmt.Errorf("cloudops: %s example: %w", row.Op, err)
	}
	b, err := decodeBody(raw)
	if err != nil {
		return fmt.Errorf("cloudops: %s example: %w", row.Op, err)
	}
	plan, ok := o.decode(b)
	if !ok {
		return fmt.Errorf("cloudops: %s refuses its own example for %s", row.Op, shape.Path)
	}
	req := o.route(plan)
	if req.Method != row.LocalMethod || (req.Header[actorHeader] == actorDevice) != row.DeviceActor {
		return fmt.Errorf("cloudops: %s route method or device actor disagrees with the operation manifest", row.Op)
	}
	if checkRoute != nil {
		return checkRoute(row, req)
	}
	return nil
}
