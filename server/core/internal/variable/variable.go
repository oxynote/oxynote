// Package variable provides the domain types for the global variables an
// organization filters its live page data by.
package variable

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sliceutil"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/shopspring/decimal"
)

// _maxValueLength is the most characters a value or an option holds, so
// a query that references one many times stays small.
const _maxValueLength = 128

// _maxOptions is the most options a list variable holds, so saving them
// stays under the database parameter limit.
const _maxOptions = 100

// _maxNameLength is the most characters a variable name, a group name or a
// key holds, since the whole tree is sent to every member of the
// organization.
const _maxNameLength = 64

// _maxDescriptionLength is the most characters a variable description
// holds, for the same reason as _maxNameLength.
const _maxDescriptionLength = 500

// All available Type constants.
const (
	// TypeList is a variable whose value is one of its options.
	TypeList Type = "list"

	// TypeNumber is a variable whose value is a decimal number.
	TypeNumber Type = "number"

	// TypeText is a variable whose value is free text.
	TypeText Type = "text"

	// TypeTimeRange is a variable whose value is a time range preset.
	TypeTimeRange Type = "time-range"
)

var (
	// ErrInvalidGroupName is returned when a group is given a name that is
	// empty or only white space.
	ErrInvalidGroupName = errutil.New(http.StatusBadRequest, "variable.invalid_group_name", "group name cannot be empty")

	// ErrGroupNameTooLong is returned when a group name holds more than
	// _maxNameLength characters.
	ErrGroupNameTooLong = errutil.New(http.StatusBadRequest, "variable.group_name_too_long", "group name cannot be longer than 64 characters")

	// ErrInvalidGroupColor is returned when a group is given a colour
	// outside the palette.
	ErrInvalidGroupColor = errutil.New(http.StatusBadRequest, "variable.invalid_group_color", "group colour must be one of the palette")

	// ErrEmptyGroupUpdate is returned when a group update sets neither a
	// name nor a colour.
	ErrEmptyGroupUpdate = errutil.New(http.StatusBadRequest, "variable.empty_group_update", "group update needs a name or a colour")

	// ErrDuplicateGroupName is returned when a group takes a name the
	// organization already uses.
	ErrDuplicateGroupName = errutil.New(http.StatusConflict, "variable.duplicate_group_name", "group name is already in use")

	// ErrGroupNotEmpty is returned when a group that still holds variables
	// is deleted.
	ErrGroupNotEmpty = errutil.New(http.StatusConflict, "variable.group_not_empty", "group still has variables")

	// ErrBuiltinGroup is returned when the built-in group is changed or
	// given variables.
	ErrBuiltinGroup = errutil.New(http.StatusForbidden, "variable.builtin_group", "built-in group cannot be changed")

	// ErrInvalidKey is returned when a variable key is not lowercase
	// letters, digits and underscores starting with a letter.
	ErrInvalidKey = errutil.New(http.StatusBadRequest, "variable.invalid_key", "key must start with a letter and hold only lowercase letters, digits and underscores")

	// ErrDuplicateKey is returned when a variable takes a key the
	// organization already uses.
	ErrDuplicateKey = errutil.New(http.StatusConflict, "variable.duplicate_key", "key is already in use")

	// ErrInvalidName is returned when a variable is given a name that is
	// empty or only white space.
	ErrInvalidName = errutil.New(http.StatusBadRequest, "variable.invalid_name", "variable name cannot be empty")

	// ErrNameTooLong is returned when a variable name holds more than
	// _maxNameLength characters.
	ErrNameTooLong = errutil.New(http.StatusBadRequest, "variable.name_too_long", "variable name cannot be longer than 64 characters")

	// ErrKeyTooLong is returned when a variable key holds more than
	// _maxNameLength characters.
	ErrKeyTooLong = errutil.New(http.StatusBadRequest, "variable.key_too_long", "key cannot be longer than 64 characters")

	// ErrDescriptionTooLong is returned when a variable description holds
	// more than _maxDescriptionLength characters.
	ErrDescriptionTooLong = errutil.New(http.StatusBadRequest, "variable.description_too_long", "description cannot be longer than 500 characters")

	// ErrInvalidType is returned when a variable carries an unknown type.
	ErrInvalidType = errutil.New(http.StatusBadRequest, "variable.invalid_type", "variable type must be list, number, text or time-range")

	// ErrMissingOptions is returned when a list variable has no options.
	ErrMissingOptions = errutil.New(http.StatusBadRequest, "variable.missing_options", "list variable needs at least one option")

	// ErrUnexpectedOptions is returned when a variable other than a list
	// is given options.
	ErrUnexpectedOptions = errutil.New(http.StatusBadRequest, "variable.unexpected_options", "only a list variable has options")

	// ErrInvalidOption is returned when an option is given an empty value.
	ErrInvalidOption = errutil.New(http.StatusBadRequest, "variable.invalid_option", "option value cannot be empty")

	// ErrValueTooLong is returned when a value, a default or an option
	// holds more than _maxValueLength characters.
	ErrValueTooLong = errutil.New(http.StatusBadRequest, "variable.value_too_long", "value cannot be longer than 128 characters")

	// ErrDuplicateOption is returned when a variable's input names the
	// same option twice.
	ErrDuplicateOption = errutil.New(http.StatusBadRequest, "variable.duplicate_option", "option is listed more than once")

	// ErrTooManyOptions is returned when a list variable has more than
	// _maxOptions options.
	ErrTooManyOptions = errutil.New(http.StatusBadRequest, "variable.too_many_options", "list variable cannot have more than 100 options")

	// ErrDuplicateOptionValue is returned when two options of a list variable
	// hold the same value.
	ErrDuplicateOptionValue = errutil.New(http.StatusBadRequest, "variable.duplicate_option_value", "option value is listed more than once")

	// ErrUnknownOption is returned when an option id does not belong to
	// the variable.
	ErrUnknownOption = errutil.New(http.StatusBadRequest, "variable.unknown_option", "option does not belong to the variable")

	// ErrUnexpectedDefault is returned when a list variable is given a
	// default value: its first option is the default.
	ErrUnexpectedDefault = errutil.New(http.StatusBadRequest, "variable.unexpected_default", "a list variable's default is its first option")

	// ErrMissingDefault is returned when a time range variable has no
	// default value.
	ErrMissingDefault = errutil.New(http.StatusBadRequest, "variable.missing_default", "time range variable needs a default value")

	// ErrInvalidNumber is returned when a number variable is given a value
	// that is not a decimal number.
	ErrInvalidNumber = errutil.New(http.StatusBadRequest, "variable.invalid_number", "value must be a decimal number")

	// ErrInvalidTimeRange is returned when a time range variable is given
	// a value that is not a known preset.
	ErrInvalidTimeRange = errutil.New(http.StatusBadRequest, "variable.invalid_time_range", "value must be a time range preset")

	// ErrBuiltinVariable is returned when anything but the default value of
	// a built-in variable is changed.
	ErrBuiltinVariable = errutil.New(http.StatusForbidden, "variable.builtin", "only the default value of a built-in variable can change")

	// ErrInvalidSortIndex is returned when a move targets a position
	// outside the list.
	ErrInvalidSortIndex = errutil.New(http.StatusBadRequest, "variable.invalid_sort_index", "sort index is out of range")
)

var (
	// _keyPattern is the shape every variable key has.
	_keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

	// _referencePattern matches a $ and the whole word after it, so a
	// longer word is never cut down to a shorter key.
	_referencePattern = regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*`)

	// _keyReferencePattern matches the start of a reference that can name
	// a key. Macros such as $__from and placeholders such as $1 cannot.
	_keyReferencePattern = regexp.MustCompile(`\$[a-z]`)

	// _stringEscapers escape a value for a string in double or single
	// quotes that reads escapes as Go does. Only a backslash, the string's
	// own quote and a line break need one.
	_stringEscapers = map[byte]*strings.Replacer{
		'"':  strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`),
		'\'': strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`),
	}
)

// String is a part of a text, such as the body of a quoted string, which a
// value written into it is escaped for.
type String struct {
	// From specifies the offset of the part's first byte.
	From int

	// To specifies the offset after the part's last byte.
	To int

	// Whole indicates that Escape takes the part's text with the values in
	// it, instead of one value.
	Whole bool

	// Backslash indicates that a backslash in the part escapes the
	// character after it. An escaped $ starts no reference.
	Backslash bool

	// Escape specifies how a value is written into the part. It returns
	// false when the part cannot hold the value.
	Escape func(v string) (string, bool)

	// Needs specifies what a value has to be for the part to hold it, such
	// as "a number". It is empty when the part holds any value.
	Needs string
}

// Type represents the kind of value a variable holds.
type Type string

// Validate reports whether the type is a known one.
func (t Type) Validate() error {
	switch t {
	case TypeList, TypeNumber, TypeText, TypeTimeRange:
		return nil
	default:
		return ErrInvalidType
	}
}

// MarshalText returns the type as text.
func (t Type) MarshalText() ([]byte, error) {
	return []byte(t), nil
}

// UnmarshalText parses a type, refusing an unknown one so a bad value is
// reported where it is decoded.
func (t *Type) UnmarshalText(text []byte) error {
	v := Type(strings.ToLower(strings.TrimSpace(string(text))))
	if err := v.Validate(); err != nil {
		return fmt.Errorf("variable type must be one of %s, %s, %s, %s, got %q", TypeList, TypeNumber, TypeText, TypeTimeRange, text)
	}

	*t = v

	return nil
}

// Group represents a named, coloured set of variables.
type Group struct {
	// ID specifies the unique identifier of the group.
	ID xid.ID `json:"id" db:"id"`

	// OrganizationID specifies the organization the group belongs to.
	OrganizationID string `json:"organizationId" db:"fk_organization_id"`

	// GroupName specifies the display name of the group.
	GroupName string `json:"groupName" db:"group_name"`

	// Color specifies the group's colour: a tag palette name, such as
	// "blue".
	Color string `json:"color" db:"color"`

	// SortIndex specifies the position of the group among its
	// organization's groups.
	SortIndex int `json:"sortIndex" db:"sort_index"`

	// Builtin indicates the group ships with every organization and
	// cannot change.
	Builtin bool `json:"builtin" db:"builtin"`

	// CreatedAt specifies the moment the group was created.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// CreatedBy specifies the user who created the group.
	CreatedBy null.String `json:"createdBy" db:"fk_created_by"`
}

// NewGroup creates a fresh instance of Group from the given input. The
// name is kept without the white space around it. It fails on an input
// Validate refuses.
func NewGroup(inp GroupCreateInput, organizationID, userID string) (Group, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return Group{}, err
	}

	return Group{
		ID:             xid.New(),
		OrganizationID: organizationID,
		GroupName:      inp.GroupName,
		Color:          inp.Color,
		CreatedAt:      timeutil.Now(),
		CreatedBy:      null.StringFrom(userID),
	}, nil
}

// AllowsChange reports whether the group can be renamed, recoloured,
// moved, deleted or given variables.
func (g Group) AllowsChange() error {
	if g.Builtin {
		return ErrBuiltinGroup
	}

	return nil
}

// ApplyUpdate returns the group renamed and/or recoloured as the input
// describes. A new name is kept without the white space around it. It
// fails on an input Validate refuses. The receiver is left untouched.
func (g Group) ApplyUpdate(inp GroupUpdateInput) (Group, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return Group{}, err
	}

	if inp.GroupName.Valid {
		g.GroupName = inp.GroupName.String
	}

	if inp.Color.Valid {
		g.Color = inp.Color.String
	}

	return g, nil
}

// GroupCreateInput is the input for creating a group.
type GroupCreateInput struct {
	// GroupName specifies the display name of the group.
	GroupName string `json:"groupName"`

	// Color specifies the group's colour: a tag palette name, such as
	// "blue".
	Color string `json:"color"`
}

// Validate reports whether the input, once sanitized, can become a group.
func (gci GroupCreateInput) Validate() error {
	sanitized := gci.sanitize()

	if err := validateGroupName(sanitized.GroupName); err != nil {
		return err
	}

	if !tag.ValidColor(sanitized.Color) {
		return ErrInvalidGroupColor
	}

	return nil
}

// sanitize returns the input with the white space around its name
// removed.
func (gci GroupCreateInput) sanitize() GroupCreateInput {
	gci.GroupName = strings.TrimSpace(gci.GroupName)

	return gci
}

// GroupUpdateInput is the input for renaming or recolouring a group. A
// field left unset keeps its current value.
type GroupUpdateInput struct {
	// GroupName specifies the new display name of the group.
	GroupName null.String `json:"groupName"`

	// Color specifies the new colour of the group.
	Color null.String `json:"color"`
}

// Validate reports whether the input, once sanitized, changes a group: at
// least one field has to be set, and a set field is held to the same rules
// as on creation.
func (gui GroupUpdateInput) Validate() error {
	sanitized := gui.sanitize()

	if !sanitized.GroupName.Valid && !sanitized.Color.Valid {
		return ErrEmptyGroupUpdate
	}

	if sanitized.GroupName.Valid {
		if err := validateGroupName(sanitized.GroupName.String); err != nil {
			return err
		}
	}

	if sanitized.Color.Valid && !tag.ValidColor(sanitized.Color.String) {
		return ErrInvalidGroupColor
	}

	return nil
}

// sanitize returns the input with the white space around its name
// removed.
func (gui GroupUpdateInput) sanitize() GroupUpdateInput {
	if gui.GroupName.Valid {
		gui.GroupName = null.StringFrom(strings.TrimSpace(gui.GroupName.String))
	}

	return gui
}

// GroupMoveInput is the input for moving a group to another position.
type GroupMoveInput struct {
	// ID specifies the group to move.
	ID xid.ID `json:"id"`

	// SortIndex specifies the position among the groups other than the
	// built-in one that the group ends up at.
	SortIndex int `json:"sortIndex"`
}

// Variable represents a named value pages filter their live data by. Its
// definition is shared by the organization.
type Variable struct {
	// ID specifies the unique identifier of the variable.
	ID xid.ID `json:"id" db:"id"`

	// OrganizationID specifies the organization the variable belongs to.
	OrganizationID string `json:"organizationId" db:"fk_organization_id"`

	// GroupID specifies the group the variable is listed under.
	GroupID xid.ID `json:"groupId" db:"fk_variable_group_id"`

	// Key specifies the name queries and text reference the variable by,
	// without the leading $.
	Key string `json:"key" db:"variable_key"`

	// Name specifies the display name of the variable.
	Name string `json:"name" db:"variable_name"`

	// Description specifies an optional explanation of the variable.
	Description null.String `json:"description" db:"description"`

	// Type specifies the kind of value the variable holds.
	Type Type `json:"type" db:"variable_type"`

	// DefaultValue specifies the value a user who set none sees. For a
	// list it is the id of the first option.
	DefaultValue null.String `json:"defaultValue" db:"default_value"`

	// SortIndex specifies the position of the variable within its group.
	SortIndex int `json:"sortIndex" db:"sort_index"`

	// Builtin indicates the variable ships with every organization and
	// only its default value can change.
	Builtin bool `json:"builtin" db:"builtin"`

	// CreatedAt specifies the moment the variable was created.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// CreatedBy specifies the user who created the variable.
	CreatedBy null.String `json:"createdBy" db:"fk_created_by"`

	// Options specifies a list variable's options in order; empty for any
	// other type.
	Options []Option `json:"options" db:"-"`
}

// NewVariable creates a fresh instance of Variable from the given input,
// with its options in order. The name is kept without the white space
// around it. It fails on an input Validate refuses. Every option gets a
// fresh id: an id named by the input could belong to another variable.
func NewVariable(inp Input, organizationID, userID string) (Variable, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return Variable{}, err
	}

	v := Variable{
		ID:             xid.New(),
		OrganizationID: organizationID,
		CreatedAt:      timeutil.Now(),
		CreatedBy:      null.StringFrom(userID),
	}

	inp.Options = slices.Clone(inp.Options)

	for i := range inp.Options {
		inp.Options[i].ID = null.Value[xid.ID]{}
	}

	return v.apply(inp), nil
}

// AllowsChange reports whether anything but the default value of the
// variable can change.
func (v Variable) AllowsChange() error {
	if v.Builtin {
		return ErrBuiltinVariable
	}

	return nil
}

// ApplyUpdate returns the variable as the input describes it. The name is
// kept without the white space around it. It fails on an input Validate
// refuses. An option keeps its id when the input names it; naming an
// option the variable does not have is refused. The receiver is left
// untouched.
func (v Variable) ApplyUpdate(inp Input) (Variable, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return Variable{}, err
	}

	for _, oi := range inp.Options {
		if !oi.ID.Valid {
			continue
		}

		if !slices.ContainsFunc(v.Options, func(o Option) bool { return o.ID == oi.ID.V }) {
			return Variable{}, ErrUnknownOption
		}
	}

	return v.apply(inp), nil
}

// apply copies the input's fields onto a copy of the variable and builds
// its options, reusing the ids the input names.
func (v Variable) apply(inp Input) Variable {
	v.GroupID = inp.GroupID
	v.Key = inp.Key
	v.Name = inp.Name
	v.Description = inp.Description
	v.Type = inp.Type
	v.DefaultValue = inp.DefaultValue
	v.Options = make([]Option, 0, len(inp.Options))

	for i, oi := range inp.Options {
		id := oi.ID.V
		if !oi.ID.Valid {
			id = xid.New()
		}

		v.Options = append(v.Options, Option{
			ID:         id,
			VariableID: v.ID,
			Value:      oi.Value,
			SortIndex:  i,
		})
	}

	if v.Type == TypeList && len(v.Options) > 0 {
		v.DefaultValue = null.StringFrom(v.Options[0].ID.String())
	}

	return v
}

// ValidateValue reports whether the value fits the variable: one of its
// options for a list, a decimal for a number, a preset for a time range
// and anything for text.
func (v Variable) ValidateValue(value string) error {
	if utf8.RuneCountInString(value) > _maxValueLength {
		return ErrValueTooLong
	}

	switch v.Type {
	case TypeList:
		if !slices.ContainsFunc(v.Options, func(o Option) bool { return o.ID.String() == value }) {
			return ErrUnknownOption
		}
	case TypeNumber:
		if _, err := decimal.NewFromString(value); err != nil {
			return ErrInvalidNumber
		}
	case TypeTimeRange:
		if !slices.Contains(document.MetricTimeRanges(), value) {
			return ErrInvalidTimeRange
		}
	case TypeText:
	}

	return nil
}

// ApplyDefault returns the variable with the given default value. A list's
// default is its first option, so the chosen one moves to the top. The
// receiver is left untouched.
func (v Variable) ApplyDefault(value string) (Variable, error) {
	if err := v.ValidateValue(value); err != nil {
		return Variable{}, err
	}

	v.DefaultValue = null.StringFrom(value)

	if v.Type != TypeList {
		return v, nil
	}

	v.Options = slices.Clone(v.Options)

	i := slices.IndexFunc(v.Options, func(o Option) bool { return o.ID.String() == value })
	sliceutil.Move(v.Options, i, 0)

	for i := range v.Options {
		v.Options[i].SortIndex = i
	}

	return v, nil
}

// Input is the input for creating a variable or replacing its
// definition.
type Input struct {
	// GroupID specifies the group the variable is listed under.
	GroupID xid.ID `json:"groupId"`

	// Key specifies the name queries and text reference the variable by,
	// without the leading $.
	Key string `json:"key"`

	// Name specifies the display name of the variable.
	Name string `json:"name"`

	// Description specifies an optional explanation of the variable.
	Description null.String `json:"description"`

	// Type specifies the kind of value the variable holds.
	Type Type `json:"type"`

	// DefaultValue specifies the value a user who set none sees. A list
	// takes none: its first option is the default.
	DefaultValue null.String `json:"defaultValue"`

	// Options specifies a list variable's options in order.
	Options []OptionInput `json:"options"`
}

// Validate reports whether the input, once sanitized, can become a
// variable. The key, name and description are held to their length limits.
func (vi Input) Validate() error {
	sanitized := vi.sanitize()

	if !_keyPattern.MatchString(sanitized.Key) {
		return ErrInvalidKey
	}

	if utf8.RuneCountInString(sanitized.Key) > _maxNameLength {
		return ErrKeyTooLong
	}

	if err := strutil.ValidateName(sanitized.Name, _maxNameLength, ErrInvalidName, ErrNameTooLong); err != nil {
		return err
	}

	if sanitized.Description.Valid && utf8.RuneCountInString(sanitized.Description.String) > _maxDescriptionLength {
		return ErrDescriptionTooLong
	}

	if err := sanitized.Type.Validate(); err != nil {
		return err
	}

	if sanitized.Type != TypeList {
		if len(sanitized.Options) > 0 {
			return ErrUnexpectedOptions
		}

		if sanitized.Type == TypeTimeRange && !sanitized.DefaultValue.Valid {
			return ErrMissingDefault
		}

		if !sanitized.DefaultValue.Valid {
			return nil
		}

		return Variable{Type: sanitized.Type}.ValidateValue(sanitized.DefaultValue.String)
	}

	if len(sanitized.Options) == 0 {
		return ErrMissingOptions
	}

	if len(sanitized.Options) > _maxOptions {
		return ErrTooManyOptions
	}

	if sanitized.DefaultValue.Valid {
		return ErrUnexpectedDefault
	}

	seenIDs := make(map[xid.ID]bool, len(sanitized.Options))
	seenValues := make(map[string]bool, len(sanitized.Options))

	for _, oi := range sanitized.Options {
		if oi.Value == "" {
			return ErrInvalidOption
		}

		if utf8.RuneCountInString(oi.Value) > _maxValueLength {
			return ErrValueTooLong
		}

		if seenValues[oi.Value] {
			return ErrDuplicateOptionValue
		}

		seenValues[oi.Value] = true

		if !oi.ID.Valid {
			continue
		}

		if seenIDs[oi.ID.V] {
			return ErrDuplicateOption
		}

		seenIDs[oi.ID.V] = true
	}

	return nil
}

// sanitize returns the input with the white space around its name and
// around each option's value removed.
func (vi Input) sanitize() Input {
	vi.Name = strings.TrimSpace(vi.Name)

	vi.Options = slices.Clone(vi.Options)

	for i := range vi.Options {
		vi.Options[i].Value = strings.TrimSpace(vi.Options[i].Value)
	}

	return vi
}

// MoveInput is the input for moving a variable to another
// position, in its own group or another one.
type MoveInput struct {
	// ID specifies the variable to move.
	ID xid.ID `json:"id"`

	// GroupID specifies the group the variable ends up in.
	GroupID xid.ID `json:"groupId"`

	// SortIndex specifies the position within that group the variable
	// ends up at.
	SortIndex int `json:"sortIndex"`
}

// ValueInput is the input for setting a variable's default value or one
// user's own value.
type ValueInput struct {
	// Value specifies the value: an option id for a list, a decimal for a
	// number, a preset for a time range, or text.
	Value string `json:"value"`
}

// Option represents one value a list variable can take.
type Option struct {
	// ID specifies the unique identifier of the option.
	ID xid.ID `json:"id" db:"id"`

	// VariableID specifies the variable the option belongs to.
	VariableID xid.ID `json:"variableId" db:"fk_variable_id"`

	// Value specifies the text the option stands for.
	Value string `json:"value" db:"option_value"`

	// SortIndex specifies the position of the option within its variable.
	SortIndex int `json:"sortIndex" db:"sort_index"`
}

// OptionInput is the input for one option of a list variable.
type OptionInput struct {
	// ID specifies the existing option this one keeps the identity of.
	// Unset creates a new option.
	ID null.Value[xid.ID] `json:"id"`

	// Value specifies the text the option stands for.
	Value string `json:"value"`
}

// GroupTree represents a group with its variables in order.
type GroupTree struct {
	Group

	// Variables specifies the group's variables in order.
	Variables []Entry `json:"variables"`
}

// Entry represents a variable with the value one user set.
type Entry struct {
	Variable

	// Value specifies the value the user who asked set, or null when they
	// set none and see the default.
	Value null.String `json:"value" db:"value"`
}

// Resolved returns the value the user sees: their own, else the default.
// A list resolves to the text of the option, not its id.
func (e Entry) Resolved() string {
	value := e.Value.ValueOrZero()
	if !e.Value.Valid {
		value = e.DefaultValue.ValueOrZero()
	}

	if e.Type != TypeList {
		return value
	}

	i := slices.IndexFunc(e.Options, func(o Option) bool { return o.ID.String() == value })
	if i < 0 {
		return ""
	}

	return e.Options[i].Value
}

// Tree represents an organization's groups in order, each with its
// variables.
type Tree []GroupTree

// NewTree arranges groups and entries, each already in order and the
// entries with their options, into a tree.
func NewTree(groups []Group, entries []Entry) Tree {
	byGroup := make(map[xid.ID][]Entry, len(groups))

	for _, e := range entries {
		byGroup[e.GroupID] = append(byGroup[e.GroupID], e)
	}

	tree := make(Tree, 0, len(groups))

	for _, g := range groups {
		vars := byGroup[g.ID]
		if vars == nil {
			vars = []Entry{}
		}

		tree = append(tree, GroupTree{
			Group:     g,
			Variables: vars,
		})
	}

	return tree
}

// Values returns the value of every variable: its value in overrides
// when it has one there, else the resolved one. An override for no
// variable is left out.
func (t Tree) Values(overrides map[string]string) (map[string]string, error) {
	values := make(map[string]string)

	for _, g := range t {
		for _, e := range g.Variables {
			value, ok := overrides[e.Key]

			switch {
			case !ok:
				value = e.Resolved()
			case utf8.RuneCountInString(value) > _maxValueLength:
				return nil, ErrValueTooLong
			}

			// a query language reads the + as an operator.
			if e.Type == TypeNumber {
				value = strings.TrimPrefix(value, "+")
			}

			values[e.Key] = value
		}
	}

	return values, nil
}

// Substitute returns the texts with every $key replaced by its value in
// values. quoted, when not nil, returns the parts of a text in order. A
// value inside one of them is escaped for it, and anywhere else it goes in
// raw. A reference to no value, such as $1 or the $__from macro, stays as
// written.
func Substitute(values map[string]string, quoted func(text string) []String, texts ...string) ([]string, error) {
	out := make([]string, len(texts))

	for i, text := range texts {
		var ss []String
		if quoted != nil {
			ss = quoted(text)
		}

		var b strings.Builder

		last := 0

		for _, ref := range _referencePattern.FindAllStringIndex(text, -1) {
			from, to := ref[0], ref[1]
			key := text[from+1 : to]

			value, ok := values[key]
			if !ok || from < last {
				continue
			}

			for len(ss) > 0 && ss[0].To <= from {
				ss = ss[1:]
			}

			if len(ss) > 0 && ss[0].From <= from {
				if ss[0].Backslash && endsWithEscape(text[ss[0].From:from]) {
					continue
				}

				if ss[0].Whole {
					from, to = ss[0].From, ss[0].To
					value = SubstituteRaw(values, text[from:to])
				}

				if value, ok = ss[0].Escape(value); !ok {
					return nil, invalidQueryValueError(text[from:to], ss[0].Needs)
				}
			}

			b.WriteString(text[last:from])
			b.WriteString(value)

			last = to
		}

		b.WriteString(text[last:])
		out[i] = b.String()
	}

	return out, nil
}

// endsWithEscape reports whether text ends with a backslash that escapes
// the character after text.
func endsWithEscape(text string) bool {
	return (len(text)-len(strings.TrimRight(text, `\`)))%2 == 1
}

// SubstituteRaw returns text with every $key replaced by its value in
// values, as it is. A query needs Substitute instead.
func SubstituteRaw(values map[string]string, text string) string {
	return _referencePattern.ReplaceAllStringFunc(text, func(ref string) string {
		if v, ok := values[ref[1:]]; ok {
			return v
		}

		return ref
	})
}

// invalidQueryValueError returns the error for a value that the part of a
// query it stands in cannot hold. refs is the text that references it.
func invalidQueryValueError(refs, needs string) error {
	return errutil.New(
		http.StatusBadRequest,
		"variable.invalid_query_value",
		"the value of %s must be %s here",
		refs,
		needs,
	)
}

// EscapedStrings returns the parts of text, a query whose strings read
// escapes as Go does. Each byte of quotes opens a string, as a backtick
// does. commentStarts are the texts that start a comment. A comment ends
// with its line, or at */ when it starts with /*.
//
// bare returns the part for the reference at the given offset outside of
// both. Its text has spaces in place of every comment and of the text
// between quotes.
func EscapedStrings(text, quotes string, commentStarts []string, bare func(text string, at int) String) []String {
	var (
		res  []String
		refs []int
	)

	blanked := []byte(text)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			blanked[i] = ' '
		}
	}

	for i := 0; i < len(text); i++ {
		if end := commentEnd(text, i, commentStarts); end > 0 {
			res = append(res, String{
				From: i + 1,
				To:   end,
				Escape: func(string) (string, bool) {
					// a value could end the comment.
					return " ", true
				},
			})
			blank(i, end)
			i = end - 1

			continue
		}

		c := text[i]
		switch {
		case c == '\\' && i+1 < len(text) && text[i+1] != '$':
			// a MetricsQL name can hold an escaped quote or #.
			i++
		case c == '$':
			refs = append(refs, len(res))
			res = append(res, String{From: i})
		case c == '`':
			end := i + 1 + strings.IndexByte(text[i+1:], '`')
			if end == i {
				end = len(text)
			}

			res = append(res, String{
				From: i + 1,
				To:   end,
				Escape: func(v string) (string, bool) {
					return v, !strings.Contains(v, "`")
				},
				Needs: "text without a backtick",
			})
			blank(i+1, end)
			i = end
		case strings.IndexByte(quotes, c) >= 0:
			end := i + 1
			for end < len(text) && text[end] != c {
				if text[end] == '\\' {
					end++
				}

				end++
			}

			end = min(end, len(text))
			escaper := _stringEscapers[c]

			res = append(res, String{
				From:      i + 1,
				To:        end,
				Backslash: true,
				Escape: func(v string) (string, bool) {
					return escaper.Replace(v), true
				},
			})
			blank(i+1, end)
			i = end
		}
	}

	// bare may look at the text after a reference, so the whole text has to
	// be blanked first. References next to each other may share one part.
	text = string(blanked)
	last := 0

	for _, i := range refs {
		if res[i].From >= last {
			res[i] = bare(text, res[i].From)
			last = res[i].To
		}
	}

	last = 0

	return slices.DeleteFunc(res, func(s String) bool {
		if s.From < last {
			return true
		}

		last = s.To

		return false
	})
}

// commentEnd returns the offset after the comment that starts at
// text[from], or 0 when none starts there.
func commentEnd(text string, from int, commentStarts []string) int {
	rest := text[from:]

	i := slices.IndexFunc(commentStarts, func(c string) bool { return strings.HasPrefix(rest, c) })
	if i < 0 {
		return 0
	}

	if commentStarts[i] == "/*" {
		if _, after, ok := strings.Cut(rest[2:], "*/"); ok {
			return len(text) - len(after)
		}
	} else if n := strings.IndexByte(rest, '\n'); n >= 0 {
		return from + n
	}

	return len(text)
}

// HasReference reports whether any of the texts may reference a
// variable, so a caller can skip fetching the tree when none does.
func HasReference(texts ...string) bool {
	return slices.ContainsFunc(texts, _keyReferencePattern.MatchString)
}

// PlaceID returns a copy of ids with id at the given index, taken out of
// its old position first when the list holds it. The index counts the
// list without id, so it may be one past the last element.
func PlaceID(ids []xid.ID, id xid.ID, index int) ([]xid.ID, error) {
	placed := slices.DeleteFunc(slices.Clone(ids), func(i xid.ID) bool { return i == id })

	if index < 0 || index > len(placed) {
		return nil, ErrInvalidSortIndex
	}

	return slices.Insert(placed, index, id), nil
}

// validateGroupName reports whether a trimmed group name is neither empty
// nor too long.
func validateGroupName(name string) error {
	return strutil.ValidateName(name, _maxNameLength, ErrInvalidGroupName, ErrGroupNameTooLong)
}
