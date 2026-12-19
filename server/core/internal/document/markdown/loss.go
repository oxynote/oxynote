package markdown

import (
	"errors"
	"strings"
)

// All available LossKind constants.
const (
	LossInvalidUTF8        LossKind = "invalid-utf8"
	LossFrontMatterKeys    LossKind = "front-matter-keys"
	LossInvalidFrontMatter LossKind = "invalid-front-matter"
	LossHeadingLevel       LossKind = "heading-level"
	LossHeadingFormatting  LossKind = "heading-formatting"
	LossCodeInLink         LossKind = "code-in-link"
	LossCodeWithMark       LossKind = "code-with-mark"
	LossUnsafeLink         LossKind = "unsafe-link"
	LossImageInText        LossKind = "image-in-text"
	LossImageInLink        LossKind = "image-in-link"
	LossRemoteImage        LossKind = "remote-image"
	LossListItemStart      LossKind = "list-item-start"
	LossListItemContent    LossKind = "list-item-content"
	LossMixedTaskList      LossKind = "mixed-task-list"
	LossOrderedTaskList    LossKind = "ordered-task-list"
	LossCalloutTitle       LossKind = "callout-title"
	LossCalloutFold        LossKind = "callout-fold"
	LossCalloutType        LossKind = "callout-type"
	LossCalloutContent     LossKind = "callout-content"
	LossContentTab         LossKind = "content-tab"
	LossDetails            LossKind = "details"
	LossTemplateTag        LossKind = "template-tag"
	LossComment            LossKind = "comment"
	LossHighlight          LossKind = "highlight"
	LossTableOfContents    LossKind = "table-of-contents"
	LossComponent          LossKind = "component"
	LossFenceAttributes    LossKind = "fence-attributes"
	LossHTMLBlock          LossKind = "html-block"
	LossHTMLLayout         LossKind = "html-layout"
	LossHTMLComment        LossKind = "html-comment"
	LossInlineHTML         LossKind = "inline-html"
	LossFootnote           LossKind = "footnote"
	LossUnresolvedLink     LossKind = "unresolved-link"
	LossMDXModule          LossKind = "mdx-module"
	LossNesting            LossKind = "nesting"
	LossNewTag             LossKind = "new-tag"
)

// ErrInvalidLossKind is returned when a loss kind is not a known one.
var ErrInvalidLossKind = errors.New("invalid loss kind")

// LossKind specifies what the conversion changed or dropped. The values
// are stable keys a client maps to its own text.
type LossKind string

// Validate reports whether the loss kind is a known one.
func (k LossKind) Validate() error {
	switch k {
	case LossInvalidUTF8,
		LossFrontMatterKeys,
		LossInvalidFrontMatter,
		LossHeadingLevel,
		LossHeadingFormatting,
		LossCodeInLink,
		LossCodeWithMark,
		LossUnsafeLink,
		LossImageInText,
		LossImageInLink,
		LossRemoteImage,
		LossListItemStart,
		LossListItemContent,
		LossMixedTaskList,
		LossOrderedTaskList,
		LossCalloutTitle,
		LossCalloutFold,
		LossCalloutType,
		LossCalloutContent,
		LossContentTab,
		LossDetails,
		LossTemplateTag,
		LossComment,
		LossHighlight,
		LossTableOfContents,
		LossComponent,
		LossFenceAttributes,
		LossHTMLBlock,
		LossHTMLLayout,
		LossHTMLComment,
		LossInlineHTML,
		LossFootnote,
		LossUnresolvedLink,
		LossMDXModule,
		LossNesting,
		LossNewTag:
		return nil
	default:
		return ErrInvalidLossKind
	}
}

// MarshalText returns the loss kind as text.
func (k LossKind) MarshalText() ([]byte, error) {
	return []byte(k), nil
}

// UnmarshalText parses a loss kind.
func (k *LossKind) UnmarshalText(text []byte) error {
	*k = LossKind(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// loss is one place where the conversion changed or dropped something.
type loss struct {
	// Kind specifies what changed.
	Kind LossKind `json:"kind"`

	// Line specifies the 1-based source line it happened on.
	Line int `json:"line"`
}
