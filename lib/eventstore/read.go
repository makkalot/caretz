package eventstore

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/makkalot/caretz/lib/types"
)

// ReadFileEvents reads one originator from an events.jsonpl stream without
// opening the store for writes. The caller owns the reader.
func ReadFileEvents(r io.Reader, originatorID string) ([]*types.Event, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 2*1024*1024)
	var events []*types.Event
	for line := 1; scanner.Scan(); line++ {
		var event storedFileEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return nil, fmt.Errorf("decode event on line %d: %w", line, err)
		}
		if event.OriginatorID == originatorID {
			events = append(events, &types.Event{
				Originator: types.NewOriginator(event.OriginatorID, event.OriginatorVersion),
				EventType:  event.EventType,
				Payload:    payloadFromStored(event.Payload),
				OccurredOn: time.Unix(event.CreatedAt, 0).UTC(),
			})
		}
	}
	return events, scanner.Err()
}
