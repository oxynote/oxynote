package variable

import (
	"cmp"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_Type_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Type Type
		Err  error
	}{
		"List":       {Type: TypeList},
		"Number":     {Type: TypeNumber},
		"Text":       {Type: TypeText},
		"Time range": {Type: TypeTimeRange},
		"Unknown":    {Type: "date", Err: ErrInvalidType},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Err, c.Type.Validate())
		})
	}
}

func Test_Type_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := TypeTimeRange.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "time-range", string(text))
}

func Test_Type_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Result Type
		Err    error
	}{
		"Unknown type": {
			Text: "date",
			Err:  assert.AnError,
		},
		"Known type with padding and capitals": {
			Text:   " Time-Range ",
			Result: TypeTimeRange,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var tp Type

			err := tp.UnmarshalText([]byte(c.Text))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, tp)
		})
	}
}

func Test_NewGroup(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input  GroupCreateInput
		Result Group
		Err    error
	}{
		"Invalid input": {
			Input: GroupCreateInput{Color: "green"},
			Err:   ErrInvalidGroupName,
		},
		"Successful creation": {
			Input: GroupCreateInput{GroupName: " Environment\t", Color: "green"},
			Result: Group{
				OrganizationID: "org",
				GroupName:      "Environment",
				Color:          "green",
				CreatedBy:      null.StringFrom("user"),
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewGroup(c.Input, "org", "user")

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.NotZero(t, res.ID)
			assert.NotZero(t, res.CreatedAt)
			testutil.AssertFilterEqual(t, c.Result, res, xid.ID{}, time.Time{})
		})
	}
}

func Test_Group_AllowsChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Group Group
		Err   error
	}{
		"Regular group": {},
		"Built-in group": {
			Group: Group{Builtin: true},
			Err:   ErrBuiltinGroup,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Group.AllowsChange())
		})
	}
}

func Test_Group_ApplyUpdate(t *testing.T) {
	t.Parallel()

	g := Group{ID: xid.New(), OrganizationID: "org", GroupName: "Environment", Color: "green", SortIndex: 2}

	updated := func(name, color string) Group {
		ng := g
		ng.GroupName = name
		ng.Color = color

		return ng
	}

	cc := map[string]struct {
		Input  GroupUpdateInput
		Result Group
		Err    error
	}{
		"Invalid input": {
			Input: GroupUpdateInput{},
			Err:   ErrEmptyGroupUpdate,
		},
		"Name only": {
			Input:  GroupUpdateInput{GroupName: null.StringFrom(" Deploys ")},
			Result: updated("Deploys", "green"),
		},
		"Colour only": {
			Input:  GroupUpdateInput{Color: null.StringFrom("blue")},
			Result: updated("Environment", "blue"),
		},
		"Both fields": {
			Input:  GroupUpdateInput{GroupName: null.StringFrom("Deploys"), Color: null.StringFrom("blue")},
			Result: updated("Deploys", "blue"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := g.ApplyUpdate(c.Input)

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
			assert.Equal(t, "Environment", g.GroupName)
		})
	}
}

func Test_GroupCreateInput_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input GroupCreateInput
		Err   error
	}{
		"Empty name": {
			Input: GroupCreateInput{Color: "green"},
			Err:   ErrInvalidGroupName,
		},
		"Name of white space only": {
			Input: GroupCreateInput{GroupName: " \t\n ", Color: "green"},
			Err:   ErrInvalidGroupName,
		},
		"Name over the length limit": {
			Input: GroupCreateInput{GroupName: strings.Repeat("a", _maxNameLength+1), Color: "green"},
			Err:   ErrGroupNameTooLong,
		},
		"Off-palette colour": {
			Input: GroupCreateInput{GroupName: "Environment", Color: "#22c55e"},
			Err:   ErrInvalidGroupColor,
		},
		"Name at the length limit": {
			Input: GroupCreateInput{GroupName: strings.Repeat("é", _maxNameLength), Color: "green"},
		},
		"Name at the limit once trimmed": {
			Input: GroupCreateInput{GroupName: " " + strings.Repeat("a", _maxNameLength) + " ", Color: "green"},
		},
		"Valid input": {
			Input: GroupCreateInput{GroupName: "Environment", Color: "green"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_GroupCreateInput_sanitize(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input  GroupCreateInput
		Result GroupCreateInput
	}{
		"Name without outer white space": {
			Input:  GroupCreateInput{GroupName: "Environment", Color: "green"},
			Result: GroupCreateInput{GroupName: "Environment", Color: "green"},
		},
		"Name with outer white space": {
			Input:  GroupCreateInput{GroupName: " Environment\n", Color: "green"},
			Result: GroupCreateInput{GroupName: "Environment", Color: "green"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Input.sanitize())
		})
	}
}

func Test_GroupUpdateInput_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input GroupUpdateInput
		Err   error
	}{
		"Neither field set": {
			Err: ErrEmptyGroupUpdate,
		},
		"Empty name": {
			Input: GroupUpdateInput{GroupName: null.StringFrom("")},
			Err:   ErrInvalidGroupName,
		},
		"Name of white space only": {
			Input: GroupUpdateInput{GroupName: null.StringFrom("   ")},
			Err:   ErrInvalidGroupName,
		},
		"Name over the length limit": {
			Input: GroupUpdateInput{GroupName: null.StringFrom(strings.Repeat("é", _maxNameLength+1))},
			Err:   ErrGroupNameTooLong,
		},
		"Off-palette colour": {
			Input: GroupUpdateInput{Color: null.StringFrom("#22c55e")},
			Err:   ErrInvalidGroupColor,
		},
		"Name only": {
			Input: GroupUpdateInput{GroupName: null.StringFrom(" Environment ")},
		},
		"Colour only": {
			Input: GroupUpdateInput{Color: null.StringFrom("green")},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_GroupUpdateInput_sanitize(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input  GroupUpdateInput
		Result GroupUpdateInput
	}{
		"Name unset": {
			Input:  GroupUpdateInput{Color: null.StringFrom("green")},
			Result: GroupUpdateInput{Color: null.StringFrom("green")},
		},
		"Name with outer white space": {
			Input:  GroupUpdateInput{GroupName: null.StringFrom(" Prod\n"), Color: null.StringFrom("green")},
			Result: GroupUpdateInput{GroupName: null.StringFrom("Prod"), Color: null.StringFrom("green")},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Input.sanitize())
		})
	}
}

func Test_NewVariable(t *testing.T) {
	t.Parallel()

	groupID := xid.New()

	foreign := xid.New()

	inp := Input{
		GroupID:     groupID,
		Key:         "region",
		Name:        " Region\t",
		Description: null.StringFrom("Cloud region"),
		Type:        TypeList,
		Options: []OptionInput{
			{ID: null.ValueFrom(foreign), Value: "eu-west-1"},
			{Value: "us-east-1"},
		},
	}

	cc := map[string]struct {
		Input Input
		Check func(t *testing.T, v Variable)
		Err   error
	}{
		"Invalid input": {
			Input: Input{Key: "region", Type: TypeText},
			Err:   ErrInvalidName,
		},
		"Successful creation": {
			Input: inp,
			Check: func(t *testing.T, v Variable) {
				t.Helper()

				// an id named by the input is replaced, and the input left untouched.
				assert.NotEqual(t, foreign, v.Options[0].ID)
				assert.Equal(t, null.ValueFrom(foreign), inp.Options[0].ID)

				assert.NotZero(t, v.ID)
				assert.NotZero(t, v.CreatedAt)
				assert.Equal(t, "org", v.OrganizationID)
				assert.Equal(t, groupID, v.GroupID)
				assert.Equal(t, "region", v.Key)
				assert.Equal(t, "Region", v.Name)
				assert.Equal(t, null.StringFrom("Cloud region"), v.Description)
				assert.Equal(t, TypeList, v.Type)
				assert.Equal(t, null.StringFrom("user"), v.CreatedBy)
				assert.False(t, v.Builtin)

				require.Len(t, v.Options, 2)
				assert.NotZero(t, v.Options[0].ID)
				assert.Equal(t, v.ID, v.Options[0].VariableID)
				assert.Equal(t, "eu-west-1", v.Options[0].Value)
				assert.Equal(t, 0, v.Options[0].SortIndex)
				assert.Equal(t, "us-east-1", v.Options[1].Value)
				assert.Equal(t, 1, v.Options[1].SortIndex)
				assert.Equal(t, null.StringFrom(v.Options[0].ID.String()), v.DefaultValue)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewVariable(c.Input, "org", "user")

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			c.Check(t, res)
		})
	}
}

func Test_Variable_AllowsChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Variable Variable
		Err      error
	}{
		"Regular variable": {},
		"Built-in variable": {
			Variable: Variable{Builtin: true},
			Err:      ErrBuiltinVariable,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Variable.AllowsChange())
		})
	}
}

func Test_Variable_ApplyUpdate(t *testing.T) {
	t.Parallel()

	id := xid.New()
	kept := Option{ID: xid.New(), VariableID: id, Value: "eu-west-1"}

	v := Variable{
		ID:      id,
		Key:     "region",
		Type:    TypeList,
		Options: []Option{kept},
	}

	cc := map[string]struct {
		Input Input
		Check func(t *testing.T, nv Variable)
		Err   error
	}{
		"Invalid input": {
			Input: Input{
				Key:  "zone",
				Type: TypeText,
			},
			Err: ErrInvalidName,
		},
		"Unknown option id": {
			Input: Input{
				Key:     "region",
				Name:    "Region",
				Type:    TypeList,
				Options: []OptionInput{{ID: null.ValueFrom(xid.New()), Value: "a"}},
			},
			Err: ErrUnknownOption,
		},
		"Kept and new options": {
			Input: Input{
				Key:  "zone",
				Name: " Zone ",
				Type: TypeList,
				Options: []OptionInput{
					{Value: "us-east-1"},
					{ID: null.ValueFrom(kept.ID), Value: "eu-west-2"},
				},
			},
			Check: func(t *testing.T, nv Variable) {
				t.Helper()

				assert.Equal(t, v.ID, nv.ID)
				assert.Equal(t, "zone", nv.Key)
				assert.Equal(t, "Zone", nv.Name)
				require.Len(t, nv.Options, 2)
				assert.NotEqual(t, kept.ID, nv.Options[0].ID)
				assert.Equal(t, Option{ID: kept.ID, VariableID: v.ID, Value: "eu-west-2", SortIndex: 1}, nv.Options[1])
				assert.Equal(t, null.StringFrom(nv.Options[0].ID.String()), nv.DefaultValue)
			},
		},
		"Type change drops options": {
			Input: Input{
				Key:          "region",
				Name:         "Region",
				Type:         TypeText,
				DefaultValue: null.StringFrom("eu"),
			},
			Check: func(t *testing.T, nv Variable) {
				t.Helper()

				assert.Equal(t, TypeText, nv.Type)
				assert.Equal(t, null.StringFrom("eu"), nv.DefaultValue)
				assert.Empty(t, nv.Options)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			nv, err := v.ApplyUpdate(c.Input)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			c.Check(t, nv)
			assert.Equal(t, "region", v.Key)
			assert.Equal(t, []Option{kept}, v.Options)
		})
	}
}

func Test_Variable_apply(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input Input
		Check func(t *testing.T, v Variable)
	}{
		"Number without options": {
			Input: Input{
				Type:         TypeNumber,
				DefaultValue: null.StringFrom("2"),
			},
			Check: func(t *testing.T, v Variable) {
				t.Helper()

				assert.Equal(t, TypeNumber, v.Type)
				assert.Equal(t, null.StringFrom("2"), v.DefaultValue)
				assert.Empty(t, v.Options)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.Check(t, Variable{ID: xid.New()}.apply(c.Input))
		})
	}
}

func Test_Variable_ValidateValue(t *testing.T) {
	t.Parallel()

	option := Option{ID: xid.New(), Value: "eu-west-1"}

	cc := map[string]struct {
		Type  Type
		Value string
		Err   error
	}{
		"Unknown option": {
			Type:  TypeList,
			Value: xid.New().String(),
			Err:   ErrUnknownOption,
		},
		"Option value instead of id": {
			Type:  TypeList,
			Value: "eu-west-1",
			Err:   ErrUnknownOption,
		},
		"Known option": {
			Type:  TypeList,
			Value: option.ID.String(),
		},
		"Not a number": {
			Type:  TypeNumber,
			Value: "two",
			Err:   ErrInvalidNumber,
		},
		"Text at the length limit": {
			Type:  TypeText,
			Value: strings.Repeat("ą", 128),
		},
		"Text over the length limit": {
			Type:  TypeText,
			Value: strings.Repeat("a", 129),
			Err:   ErrValueTooLong,
		},
		"Empty number": {
			Type:  TypeNumber,
			Value: "",
			Err:   ErrInvalidNumber,
		},
		"Decimal number": {
			Type:  TypeNumber,
			Value: "-2.5",
		},
		"Unknown preset": {
			Type:  TypeTimeRange,
			Value: "last_3_days",
			Err:   ErrInvalidTimeRange,
		},
		"Known preset": {
			Type:  TypeTimeRange,
			Value: "this_week_so_far",
		},
		"Any text": {
			Type:  TypeText,
			Value: "",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := Variable{Type: c.Type, Options: []Option{option}}.ValidateValue(c.Value)
			assert.Equal(t, c.Err, err)
		})
	}
}

func Test_Variable_ApplyDefault(t *testing.T) {
	t.Parallel()

	id := xid.New()

	options := []Option{
		{ID: xid.New(), VariableID: id, Value: "5m"},
		{ID: xid.New(), VariableID: id, Value: "5s", SortIndex: 1},
		{ID: xid.New(), VariableID: id, Value: "1h", SortIndex: 2},
	}

	v := Variable{ID: id, Type: TypeList, Options: options}

	cc := map[string]struct {
		Variable Variable
		Value    string
		Result   Variable
		Err      error
	}{
		"Invalid value": {
			Variable: Variable{Type: TypeNumber},
			Value:    "two",
			Err:      ErrInvalidNumber,
		},
		"Number": {
			Variable: Variable{Type: TypeNumber},
			Value:    "3",
			Result:   Variable{Type: TypeNumber, DefaultValue: null.StringFrom("3")},
		},
		"List option moves to the top": {
			Variable: v,
			Value:    options[2].ID.String(),
			Result: Variable{
				ID:           id,
				Type:         TypeList,
				DefaultValue: null.StringFrom(options[2].ID.String()),
				Options: []Option{
					{ID: options[2].ID, VariableID: id, Value: "1h"},
					{ID: options[0].ID, VariableID: id, Value: "5m", SortIndex: 1},
					{ID: options[1].ID, VariableID: id, Value: "5s", SortIndex: 2},
				},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := c.Variable.ApplyDefault(c.Value)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
			assert.Equal(t, 2, options[2].SortIndex)
		})
	}
}

func Test_Input_Validate(t *testing.T) {
	t.Parallel()

	base := Input{
		Key:  "region",
		Name: "Region",
		Type: TypeList,
		Options: []OptionInput{
			{Value: "eu-west-1"},
		},
	}

	dupID := xid.New()

	with := func(fn func(*Input)) Input {
		vi := base
		fn(&vi)

		return vi
	}

	cc := map[string]struct {
		Input Input
		Err   error
	}{
		"Key with a dollar": {
			Input: with(func(vi *Input) { vi.Key = "$region" }),
			Err:   ErrInvalidKey,
		},
		"Key starting with a digit": {
			Input: with(func(vi *Input) { vi.Key = "1region" }),
			Err:   ErrInvalidKey,
		},
		"Key with capitals": {
			Input: with(func(vi *Input) { vi.Key = "Region" }),
			Err:   ErrInvalidKey,
		},
		"Key over the length limit": {
			Input: with(func(vi *Input) { vi.Key = strings.Repeat("a", _maxNameLength+1) }),
			Err:   ErrKeyTooLong,
		},
		"Key at the length limit": {
			Input: with(func(vi *Input) { vi.Key = strings.Repeat("a", _maxNameLength) }),
		},
		"Empty name": {
			Input: with(func(vi *Input) { vi.Name = "" }),
			Err:   ErrInvalidName,
		},
		"Name of white space only": {
			Input: with(func(vi *Input) { vi.Name = " \t\n " }),
			Err:   ErrInvalidName,
		},
		"Name over the length limit": {
			Input: with(func(vi *Input) { vi.Name = strings.Repeat("a", _maxNameLength+1) }),
			Err:   ErrNameTooLong,
		},
		"Name at the length limit": {
			Input: with(func(vi *Input) { vi.Name = strings.Repeat("é", _maxNameLength) }),
		},
		"Description over the length limit": {
			Input: with(func(vi *Input) { vi.Description = null.StringFrom(strings.Repeat("a", _maxDescriptionLength+1)) }),
			Err:   ErrDescriptionTooLong,
		},
		"Description at the length limit": {
			Input: with(func(vi *Input) { vi.Description = null.StringFrom(strings.Repeat("a", _maxDescriptionLength)) }),
		},
		"Unknown type": {
			Input: with(func(vi *Input) { vi.Type = "date" }),
			Err:   ErrInvalidType,
		},
		"List without options": {
			Input: with(func(vi *Input) { vi.Options = nil }),
			Err:   ErrMissingOptions,
		},
		"List with a default": {
			Input: with(func(vi *Input) { vi.DefaultValue = null.StringFrom("eu-west-1") }),
			Err:   ErrUnexpectedDefault,
		},
		"List with an empty option": {
			Input: with(func(vi *Input) { vi.Options = []OptionInput{{Value: ""}} }),
			Err:   ErrInvalidOption,
		},
		"List with an option of white space only": {
			Input: with(func(vi *Input) { vi.Options = []OptionInput{{Value: "   "}} }),
			Err:   ErrInvalidOption,
		},
		"List with an option over the length limit": {
			Input: with(func(vi *Input) { vi.Options = []OptionInput{{Value: strings.Repeat("a", 129)}} }),
			Err:   ErrValueTooLong,
		},
		"List naming one option twice": {
			Input: with(func(vi *Input) {
				vi.Options = []OptionInput{{ID: null.ValueFrom(dupID), Value: "a"}, {ID: null.ValueFrom(dupID), Value: "b"}}
			}),
			Err: ErrDuplicateOption,
		},
		"List with too many options": {
			Input: with(func(vi *Input) {
				vi.Options = make([]OptionInput, _maxOptions+1)
				for i := range vi.Options {
					vi.Options[i] = OptionInput{Value: strings.Repeat("a", i+1)}
				}
			}),
			Err: ErrTooManyOptions,
		},
		"List with the most options": {
			Input: with(func(vi *Input) {
				vi.Options = make([]OptionInput, _maxOptions)
				for i := range vi.Options {
					vi.Options[i] = OptionInput{Value: strings.Repeat("a", i+1)}
				}
			}),
		},
		"List repeating an option value": {
			Input: with(func(vi *Input) {
				vi.Options = []OptionInput{{Value: "a"}, {Value: "a"}}
			}),
			Err: ErrDuplicateOptionValue,
		},
		"List repeating an option value padded with white space": {
			Input: with(func(vi *Input) {
				vi.Options = []OptionInput{{Value: "prod"}, {Value: "prod "}}
			}),
			Err: ErrDuplicateOptionValue,
		},
		"List keeping two options": {
			Input: with(func(vi *Input) {
				vi.Options = []OptionInput{{ID: null.ValueFrom(xid.New()), Value: "a"}, {ID: null.ValueFrom(xid.New()), Value: "b"}, {Value: "c"}}
			}),
		},
		"Valid list": {
			Input: base,
		},
		"Number with options": {
			Input: with(func(vi *Input) { vi.Type = TypeNumber }),
			Err:   ErrUnexpectedOptions,
		},
		"Number with an invalid default": {
			Input: with(func(vi *Input) {
				vi.Type = TypeNumber
				vi.Options = nil
				vi.DefaultValue = null.StringFrom("two")
			}),
			Err: ErrInvalidNumber,
		},
		"Number without a default": {
			Input: with(func(vi *Input) {
				vi.Type = TypeNumber
				vi.Options = nil
			}),
		},
		"Text with a default": {
			Input: with(func(vi *Input) {
				vi.Type = TypeText
				vi.Options = nil
				vi.DefaultValue = null.StringFrom("relay-2.14.0")
			}),
		},
		"Time range without a default": {
			Input: with(func(vi *Input) {
				vi.Type = TypeTimeRange
				vi.Options = nil
			}),
			Err: ErrMissingDefault,
		},
		"Time range with an unknown preset": {
			Input: with(func(vi *Input) {
				vi.Type = TypeTimeRange
				vi.Options = nil
				vi.DefaultValue = null.StringFrom("forever")
			}),
			Err: ErrInvalidTimeRange,
		},
		"Valid time range": {
			Input: with(func(vi *Input) {
				vi.Type = TypeTimeRange
				vi.Options = nil
				vi.DefaultValue = null.StringFrom("last_7_days")
			}),
		},
		"Name with outer white space": {
			Input: with(func(vi *Input) { vi.Name = " Region\t" }),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_Input_sanitize(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input  Input
		Result Input
	}{
		"Name without outer white space": {
			Input:  Input{Key: "region", Name: "Region", Type: TypeText},
			Result: Input{Key: "region", Name: "Region", Type: TypeText},
		},
		"Name with outer white space": {
			Input:  Input{Key: "region", Name: " Region\t", Type: TypeText},
			Result: Input{Key: "region", Name: "Region", Type: TypeText},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Input.sanitize())
		})
	}
}

func Test_NewTree(t *testing.T) {
	t.Parallel()

	g1 := Group{ID: xid.New(), GroupName: "Metrics"}
	g2 := Group{ID: xid.New(), GroupName: "Deploys"}

	v1 := Entry{ID: xid.New(), GroupID: g1.ID, Type: TypeList}
	v2 := Entry{ID: xid.New(), GroupID: g1.ID, Type: TypeText, Value: null.StringFrom("a")}

	cc := map[string]struct {
		Groups  []Group
		Entries []Entry
		Result  Tree
	}{
		"Groups with and without variables": {
			Groups:  []Group{g1, g2},
			Entries: []Entry{v1, v2},
			Result: Tree{
				{Group: g1, Variables: []Entry{v1, v2}},
				{Group: g2, Variables: []Entry{}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, NewTree(c.Groups, c.Entries))
		})
	}
}

func Test_Entry_Resolved(t *testing.T) {
	t.Parallel()

	a := Option{ID: xid.New(), Value: "prod"}
	b := Option{ID: xid.New(), Value: "staging"}

	cc := map[string]struct {
		Entry  Entry
		Result string
	}{
		"Own value": {
			Entry:  Entry{Type: TypeText, DefaultValue: null.StringFrom("x"), Value: null.StringFrom("y")},
			Result: "y",
		},
		"Default value": {
			Entry:  Entry{Type: TypeText, DefaultValue: null.StringFrom("x")},
			Result: "x",
		},
		"No value": {
			Entry: Entry{Type: TypeText},
		},
		"Number": {
			Entry:  Entry{Type: TypeNumber, DefaultValue: null.StringFrom("1.5")},
			Result: "1.5",
		},
		"Time range": {
			Entry:  Entry{Type: TypeTimeRange, DefaultValue: null.StringFrom("last_24_hours")},
			Result: "last_24_hours",
		},
		"List own option": {
			Entry:  Entry{Type: TypeList, DefaultValue: null.StringFrom(a.ID.String()), Options: []Option{a, b}, Value: null.StringFrom(b.ID.String())},
			Result: "staging",
		},
		"List default option": {
			Entry:  Entry{Type: TypeList, DefaultValue: null.StringFrom(a.ID.String()), Options: []Option{a, b}},
			Result: "prod",
		},
		"List unknown option": {
			Entry: Entry{Type: TypeList, Options: []Option{a, b}, Value: null.StringFrom(xid.New().String())},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Entry.Resolved())
		})
	}
}

func Test_Tree_Values(t *testing.T) {
	t.Parallel()

	env := Option{ID: xid.New(), Value: "prod"}

	tree := Tree{
		{Variables: []Entry{
			{Key: "metric_range", Type: TypeTimeRange, DefaultValue: null.StringFrom("last_24_hours")},
			{Key: "env", Type: TypeList, DefaultValue: null.StringFrom(env.ID.String()), Options: []Option{env}},
		}},
		{Variables: []Entry{
			{Key: "step", Type: TypeText, DefaultValue: null.StringFrom("5m"), Value: null.StringFrom("1m")},
			{Key: "limit", Type: TypeNumber, DefaultValue: null.StringFrom("+5")},
		}},
	}

	cc := map[string]struct {
		Overrides map[string]string
		Result    map[string]string
		Err       error
	}{
		"Resolved values": {
			Result: map[string]string{"metric_range": "last_24_hours", "env": "prod", "step": "1m", "limit": "5"},
		},
		"Overridden values": {
			Overrides: map[string]string{"step": "30s", "env": "dev", "other": "x", "limit": "+7"},
			Result:    map[string]string{"metric_range": "last_24_hours", "env": "dev", "step": "30s", "limit": "7"},
		},
		"Longest override": {
			Overrides: map[string]string{"step": strings.Repeat("ž", 128)},
			Result:    map[string]string{"metric_range": "last_24_hours", "env": "prod", "limit": "5", "step": strings.Repeat("ž", 128)},
		},
		"Override that is too long": {
			Overrides: map[string]string{"step": strings.Repeat("x", 129)},
			Err:       ErrValueTooLong,
		},
		"Long override for no variable": {
			Overrides: map[string]string{"other": strings.Repeat("x", 129)},
			Result:    map[string]string{"metric_range": "last_24_hours", "env": "prod", "step": "1m", "limit": "5"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := tree.Values(c.Overrides)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_commentEnd(t *testing.T) {
	t.Parallel()

	all := []string{"#", "//", "/*"}

	cc := map[string]struct {
		Text     string
		Comments []string
		Result   int
	}{
		"No comment":                    {Text: "a#b", Comments: all},
		"Hash to the end of the line":   {Text: "#ab\nc", Comments: []string{"#"}, Result: 3},
		"Hash to the end":               {Text: "#ab", Comments: []string{"#"}, Result: 3},
		"Hash that is no comment":       {Text: "#ab", Comments: []string{"//", "/*"}},
		"Slashes to the end of a line":  {Text: "//a\nc", Comments: all, Result: 3},
		"Block":                         {Text: "/*\n*/c", Comments: all, Result: 5},
		"Block that shares no asterisk": {Text: "/*/a", Comments: all, Result: 4},
		"Slashes that are no comment":   {Text: "//a", Comments: []string{"#"}},
		"Block that is no comment":      {Text: "/*a*/", Comments: []string{"#"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, commentEnd(c.Text, 0, c.Comments))
		})
	}
}

func Test_Substitute(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"metric_range": "last_24_hours",
		"env":          "prod",
		"step":         "1m",
		"name":         "o'brien",
		"tick":         "a`b",
	}

	bare := func(_ string, at int) String {
		return String{
			From: at,
			To:   at + 1,
			Escape: func(v string) (string, bool) {
				return v, v != "a`b"
			},
			Needs: "a name",
		}
	}

	cc := map[string]struct {
		Quoted func(text string) []String
		Texts  []string
		Result []string
		Err    error
	}{
		"No texts": {
			Result: []string{},
		},
		"Several texts": {
			Texts:  []string{"$env", "up", "$step"},
			Result: []string{"prod", "up", "1m"},
		},
		"No reference": {
			Texts:  []string{"SELECT 1"},
			Result: []string{"SELECT 1"},
		},
		"Raw value": {
			Texts:  []string{"WHERE name = '$name'"},
			Result: []string{"WHERE name = 'o'brien'"},
		},
		"Inside a word": {
			Texts:  []string{"requests_$env"},
			Result: []string{"requests_prod"},
		},
		"Several references": {
			Texts:  []string{"$env $step $env"},
			Result: []string{"prod 1m prod"},
		},
		"Longer word": {
			Texts:  []string{"$metric_range_x $envX"},
			Result: []string{"$metric_range_x $envX"},
		},
		"Unknown name": {
			Texts:  []string{"$other"},
			Result: []string{"$other"},
		},
		"Macros and placeholders": {
			Texts:  []string{"$1 $__from ${__from} $__timeGroup(time, $step)"},
			Result: []string{"$1 $__from ${__from} $__timeGroup(time, 1m)"},
		},
		"Unsupported syntax": {
			Texts:  []string{"${env} [[env]] ${env:sqlstring} $"},
			Result: []string{"${env} [[env]] ${env:sqlstring} $"},
		},
		"Value escaped for its string": {
			Quoted: func(text string) []String {
				return EscapedStrings(text, `'`, []string{"#"}, bare)
			},
			Texts:  []string{`'$name' $name '$env'`, `$name`},
			Result: []string{`'o\'brien' o'brien 'prod'`, `o'brien`},
		},
		"Value a string cannot hold": {
			Quoted: func(text string) []String {
				return EscapedStrings(text, "", []string{"#"}, bare)
			},
			Texts: []string{"`$tick`"},
			Err:   invalidQueryValueError("$tick", "text without a backtick"),
		},
		"Value refused outside a string": {
			Quoted: func(text string) []String {
				return EscapedStrings(text, "", []string{"#"}, bare)
			},
			Texts: []string{"$env $tick"},
			Err:   invalidQueryValueError("$tick", "a name"),
		},
		"Escaped reference in a string": {
			Quoted: func(text string) []String {
				return EscapedStrings(text, `"`, []string{"#"}, bare)
			},
			Texts:  []string{`"\$env \\$env" "\$env`, "`\\$env`"},
			Result: []string{`"\$env \\prod" "\$env`, "`\\prod`"},
		},
		"Value refused in a part written as a whole": {
			Quoted: func(text string) []String {
				return []String{{
					To:    len(text),
					Whole: true,
					Escape: func(string) (string, bool) {
						return "", false
					},
					Needs: "a name",
				}}
			},
			Texts: []string{"a_$env-$step"},
			Err:   invalidQueryValueError("a_$env-$step", "a name"),
		},
		"Part written as a whole": {
			Quoted: func(text string) []String {
				return []String{{
					From:  2,
					To:    len(text) - 2,
					Whole: true,
					Escape: func(v string) (string, bool) {
						return "<" + v + ">", true
					},
				}}
			},
			Texts:  []string{"a $1-$env-$step-x b"},
			Result: []string{"a <$1-prod-1m-x> b"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := Substitute(values, c.Quoted, c.Texts...)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_endsWithEscape(t *testing.T) {
	t.Parallel()

	assert.False(t, endsWithEscape(""))
	assert.False(t, endsWithEscape(`\a`))
	assert.True(t, endsWithEscape(`a\`))
	assert.False(t, endsWithEscape(`a\\`))
	assert.True(t, endsWithEscape(`\\\`))
}

func Test_SubstituteRaw(t *testing.T) {
	t.Parallel()

	values := map[string]string{"env": "prod eu"}

	assert.Equal(t, "a-prod eu-$other $1", SubstituteRaw(values, "a-$env-$other $1"))
}

func Test_invalidQueryValueError(t *testing.T) {
	t.Parallel()

	err := invalidQueryValueError("$env", "a number")
	assert.Equal(t, "the value of $env must be a number here", err.Error())
	assert.Equal(t, http.StatusBadRequest, errutil.StatusCode(err, false))
}

func Test_EscapedStrings(t *testing.T) {
	t.Parallel()

	value := "a\"b'c\\d\ne`f"

	cc := map[string]struct {
		Text   string
		Quotes string
		// Comments are the texts that start a comment, # when empty.
		Comments []string
		// Bare is the length of a part outside the strings, 2 when zero.
		Bare int
		// Blanked is the text a part outside the strings is found in, Text
		// when empty.
		Blanked string
		Result  [][2]int
		// Escaped is how each part writes value. An empty one refuses
		// it.
		Escaped []string
	}{
		"No string": {
			Text:   "up",
			Quotes: `"'`,
			Result: [][2]int{},
		},
		"Double quotes": {
			Text:    `a "b\"c" d`,
			Quotes:  `"'`,
			Result:  [][2]int{{3, 7}},
			Escaped: []string{"a\\\"b'c\\\\d\\ne`f"},
		},
		"Single quotes": {
			Text:    `'b'`,
			Quotes:  `"'`,
			Result:  [][2]int{{1, 2}},
			Escaped: []string{"a\"b\\'c\\\\d\\ne`f"},
		},
		"Quote that opens no string": {
			Text:   `'b'`,
			Quotes: `"`,
			Result: [][2]int{},
		},
		"Backticks": {
			Text:    "`a\\` x",
			Quotes:  `"`,
			Result:  [][2]int{{1, 3}},
			Escaped: []string{""},
		},
		"Comment": {
			Text:    "# \"a\n\"b\"",
			Quotes:  `"`,
			Result:  [][2]int{{1, 4}, {6, 7}},
			Escaped: []string{" ", "a\\\"b'c\\\\d\\ne`f"},
		},
		"Comment to the end": {
			Text:    `"a" # "b"`,
			Quotes:  `"`,
			Result:  [][2]int{{1, 2}, {5, 9}},
			Escaped: []string{"a\\\"b'c\\\\d\\ne`f", " "},
		},
		"Reference between strings": {
			Text:    "\"a\" $a `b`",
			Quotes:  `"`,
			Blanked: "\" \" $a ` `",
			Result:  [][2]int{{1, 2}, {4, 6}, {8, 9}},
			Escaped: []string{"a\\\"b'c\\\\d\\ne`f", "bare", ""},
		},
		"Reference after a comment": {
			Text:    "(# b\n$a # c",
			Quotes:  `"`,
			Blanked: "(   \n$a    ",
			Result:  [][2]int{{2, 4}, {5, 7}, {9, 11}},
			Escaped: []string{" ", "bare", " "},
		},
		"Slashes that open no comment": {
			Text:    `// "a" /* "b`,
			Quotes:  `"`,
			Result:  [][2]int{{4, 5}, {11, 12}},
			Escaped: []string{"a\\\"b'c\\\\d\\ne`f", "a\\\"b'c\\\\d\\ne`f"},
		},
		"Slash comments": {
			Text:     "// a\" #\n$a /* # \"\n */$b\"c\"",
			Quotes:   `"`,
			Comments: []string{"#", "//", "/*"},
			Blanked:  "       \n$a           $b\" \"",
			Result:   [][2]int{{1, 7}, {8, 10}, {12, 21}, {21, 23}, {24, 25}},
			Escaped:  []string{" ", "bare", " ", "bare", "a\\\"b'c\\\\d\\ne`f"},
		},
		"Escaped characters outside a string": {
			Text:    `a\#b\"c\$d "e"`,
			Quotes:  `"`,
			Blanked: `a\#b\"c\$d " "`,
			Result:  [][2]int{{8, 10}, {12, 13}},
			Escaped: []string{"bare", "a\\\"b'c\\\\d\\ne`f"},
		},
		"Hash that is no comment": {
			Text:     "a#$b // c",
			Quotes:   `"`,
			Comments: []string{"//", "/*"},
			Blanked:  "a#$b     ",
			Result:   [][2]int{{2, 4}, {6, 9}},
			Escaped:  []string{"bare", " "},
		},
		"References outside a string": {
			Text:    `$a "$b" $c$d ({$e}) $f`,
			Quotes:  `"`,
			Blanked: `$a "  " $c$d ({$e}) $f`,
			Result:  [][2]int{{0, 2}, {4, 6}, {8, 10}, {10, 12}, {15, 17}, {20, 22}},
			Escaped: []string{"bare", "a\\\"b'c\\\\d\\ne`f", "bare", "bare", "bare", "bare"},
		},
		"References in one part": {
			Text:    `[$a$b`,
			Quotes:  `"`,
			Bare:    4,
			Result:  [][2]int{{1, 5}},
			Escaped: []string{"bare"},
		},
		"Unclosed strings": {
			Text:    "\"a\\",
			Quotes:  `"`,
			Result:  [][2]int{{1, 3}},
			Escaped: []string{"a\\\"b'c\\\\d\\ne`f"},
		},
		"Unclosed backticks": {
			Text:    "`a",
			Quotes:  `"`,
			Result:  [][2]int{{1, 2}},
			Escaped: []string{""},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			comments := c.Comments
			if comments == nil {
				comments = []string{"#"}
			}

			res := EscapedStrings(c.Text, c.Quotes, comments, func(text string, at int) String {
				assert.Equal(t, cmp.Or(c.Blanked, c.Text), text)

				return String{
					From: at,
					To:   at + cmp.Or(c.Bare, 2),
					Escape: func(string) (string, bool) {
						return "bare", true
					},
				}
			})

			bounds := make([][2]int, 0, len(res))

			for i, s := range res {
				bounds = append(bounds, [2]int{s.From, s.To})

				escaped, ok := s.Escape(value)
				assert.Equal(t, c.Escaped[i] != "", ok)

				if ok {
					assert.Equal(t, c.Escaped[i], escaped)
				}
			}

			assert.Equal(t, c.Result, bounds)
		})
	}
}

func Test_HasReference(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Texts  []string
		Result bool
	}{
		"No texts":           {},
		"No reference":       {Texts: []string{"up", "SELECT 1"}},
		"Macros and numbers": {Texts: []string{"$__from ${__to} $1 $Env $"}},
		"Reference":          {Texts: []string{"up", `up{env="$env"}`}, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, HasReference(c.Texts...))
		})
	}
}

func Test_PlaceID(t *testing.T) {
	t.Parallel()

	a, b, c, d := xid.New(), xid.New(), xid.New(), xid.New()

	cc := map[string]struct {
		IDs    []xid.ID
		ID     xid.ID
		Index  int
		Result []xid.ID
		Err    error
	}{
		"Negative index": {
			IDs:   []xid.ID{a, b},
			ID:    a,
			Index: -1,
			Err:   ErrInvalidSortIndex,
		},
		"Index past the end of the list without the id": {
			IDs:   []xid.ID{a, b},
			ID:    a,
			Index: 2,
			Err:   ErrInvalidSortIndex,
		},
		"Move forward": {
			IDs:    []xid.ID{a, b, c},
			ID:     a,
			Index:  2,
			Result: []xid.ID{b, c, a},
		},
		"Move backward": {
			IDs:    []xid.ID{a, b, c},
			ID:     c,
			Index:  0,
			Result: []xid.ID{c, a, b},
		},
		"Insert a new id at the end": {
			IDs:    []xid.ID{a, b},
			ID:     d,
			Index:  2,
			Result: []xid.ID{a, b, d},
		},
		"Insert into an empty list": {
			IDs:    []xid.ID{},
			ID:     d,
			Index:  0,
			Result: []xid.ID{d},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := PlaceID(c.IDs, c.ID, c.Index)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
