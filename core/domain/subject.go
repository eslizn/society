package domain

import "strings"

// SubjectKind classifies any addressable actor, container, or artifact in Society.
type SubjectKind string

const (
	SubjectUnspecified     SubjectKind = ""
	SubjectSelf            SubjectKind = "self"
	SubjectUser            SubjectKind = "user"
	SubjectRoom            SubjectKind = "room"
	SubjectChannel         SubjectKind = "channel"
	SubjectOfficialAccount SubjectKind = "official_account"
	SubjectShop            SubjectKind = "shop"
	SubjectSymbol          SubjectKind = "symbol"
	SubjectWork            SubjectKind = "work"
	SubjectTopic           SubjectKind = "topic"
	SubjectConversation    SubjectKind = "conversation"
	SubjectFeed            SubjectKind = "feed"
	SubjectMessage         SubjectKind = "message"
	SubjectPublication     SubjectKind = "publication"
	SubjectComment         SubjectKind = "comment"
	SubjectCollection      SubjectKind = "collection"
	SubjectDraft           SubjectKind = "draft"
)

// String returns the string form of k.
func (k SubjectKind) String() string { return string(k) }

// Valid reports whether k is a canonical SubjectKind value.
func (k SubjectKind) Valid() bool {
	switch k {
	case SubjectSelf, SubjectUser, SubjectRoom, SubjectChannel, SubjectOfficialAccount,
		SubjectShop, SubjectSymbol, SubjectWork, SubjectTopic, SubjectConversation, SubjectFeed,
		SubjectMessage, SubjectPublication, SubjectComment, SubjectCollection, SubjectDraft:
		return true
	default:
		return false
	}
}

// SubjectRef uniquely identifies a platform actor, container, or item with
// optional container scoping and a round-trippable opaque access token
// (for example Xiaohongshu xsec_token or Telegram access_hash).
type SubjectRef struct {
	Kind        SubjectKind `json:"kind"`
	ContainerID string      `json:"container_id,omitempty"`
	ID          string      `json:"id,omitempty"`
	Token       string      `json:"token,omitempty"`
}

// IsZero reports whether s is unset.
func (s SubjectRef) IsZero() bool {
	return s.Kind == "" && s.ContainerID == "" && s.ID == "" && s.Token == ""
}

// Validate checks that s specifies a valid SubjectKind and required ID fields.
func (s SubjectRef) Validate() error {
	if !s.Kind.Valid() {
		return WrapError(ErrInvalidArgument, "invalid subject kind: "+string(s.Kind))
	}
	switch s.Kind {
	case SubjectSelf, SubjectFeed:
		return nil
	case SubjectMessage, SubjectComment:
		if strings.TrimSpace(s.ID) == "" {
			return WrapError(ErrInvalidArgument, "subject id is required for "+string(s.Kind))
		}
		return nil
	default:
		if strings.TrimSpace(s.ID) == "" {
			return WrapError(ErrInvalidArgument, "subject id is required for "+string(s.Kind))
		}
		return nil
	}
}

// Key returns a deterministic non-token identity key suitable for map indexing and dedup.
func (s SubjectRef) Key() string {
	return string(s.Kind) + ":" + s.ContainerID + ":" + s.ID
}

// SelfSubject returns a SubjectRef targeting the authenticated account itself.
func SelfSubject() SubjectRef { return SubjectRef{Kind: SubjectSelf} }

// UserSubject returns a SubjectRef targeting a user ID.
func UserSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectUser, ID: id} }

// RoomSubject returns a SubjectRef targeting a group room ID.
func RoomSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectRoom, ID: id} }

// ChannelSubject returns a SubjectRef targeting a broadcast channel ID.
func ChannelSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectChannel, ID: id} }

// OfficialAccountSubject returns a SubjectRef targeting an official/subscription account ID.
func OfficialAccountSubject(id string) SubjectRef {
	return SubjectRef{Kind: SubjectOfficialAccount, ID: id}
}

// ShopSubject returns a SubjectRef targeting a merchant/POI shop ID.
func ShopSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectShop, ID: id} }

// SymbolSubject returns a SubjectRef targeting a stock/ticker symbol ID.
func SymbolSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectSymbol, ID: id} }

// WorkSubject returns a SubjectRef targeting a cultural or media work ID
// (for example "movie:1292052", "book:2567698", "music:1403307", "game:10734241").
func WorkSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectWork, ID: id} }

// TopicSubject returns a SubjectRef targeting a hashtag or community topic.
func TopicSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectTopic, ID: id} }

// ConversationSubject returns a SubjectRef targeting a DM or room conversation.
func ConversationSubject(id string) SubjectRef {
	return SubjectRef{Kind: SubjectConversation, ID: id}
}

// FeedSubject returns a SubjectRef targeting a named content feed stream.
func FeedSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectFeed, ID: id} }

// MessageSubject returns a SubjectRef targeting a message within a conversation.
func MessageSubject(conversationID, messageID string) SubjectRef {
	return SubjectRef{Kind: SubjectMessage, ContainerID: conversationID, ID: messageID}
}

// PublicationSubject returns a SubjectRef targeting a publication with optional token.
func PublicationSubject(id, token string) SubjectRef {
	return SubjectRef{Kind: SubjectPublication, ID: id, Token: token}
}

// CommentSubject returns a SubjectRef targeting a comment scoped to its parent target.
func CommentSubject(targetID, commentID string) SubjectRef {
	return SubjectRef{Kind: SubjectComment, ContainerID: targetID, ID: commentID}
}

// CollectionSubject returns a SubjectRef targeting a saved collection/bookmark item.
func CollectionSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectCollection, ID: id} }

// DraftSubject returns a SubjectRef targeting a local or remote content draft.
func DraftSubject(id string) SubjectRef { return SubjectRef{Kind: SubjectDraft, ID: id} }
