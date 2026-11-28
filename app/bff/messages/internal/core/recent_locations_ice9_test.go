package core

import (
	"testing"

	"github.com/teamgram/proto/mtproto"
)

// messages.getRecentLocations answers an empty list, not a refusal (#306).
func TestRecentLocationsAreAnEmptyList(t *testing.T) {
	var core MessagesCore
	answer, err := core.MessagesGetRecentLocations(&mtproto.TLMessagesGetRecentLocations{})
	if err != nil {
		t.Fatalf("refused: %v - the client backs off and retries", err)
	}
	if answer.GetPredicateName() != mtproto.Predicate_messages_messages || len(answer.GetMessages()) != 0 {
		t.Fatalf("answered %s with %d messages, want an empty messages.messages",
			answer.GetPredicateName(), len(answer.GetMessages()))
	}
	x := mtproto.GetEncodeBuf()
	defer mtproto.PutEncodeBuf(x)
	answer.Encode(x, 227)
	if x.GetOffset() == 0 {
		t.Fatal("encoded to nothing")
	}
}
