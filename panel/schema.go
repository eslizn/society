package panel

import "regexp"

// identifier is a column or resource key that can be quoted into SQL.
var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Meta names a resource in the navigation and on its pages.
type Meta struct {
	Key      string
	Label    string
	Singular string
	Group    string
	Icon     string
	Sort     int
}

// Option is one choice in a select field.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Choice returns a select option.
func Choice(value, label string) Option {
	return Option{Value: value, Label: label}
}

// Field is one input on a resource form.
type Field struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Must     bool     `json:"required,omitempty"`
	Options  []Option `json:"options,omitempty"`
	Source   string   `json:"source,omitempty"`
	Help     string   `json:"help,omitempty"`
	Prefix   string   `json:"prefix,omitempty"`
	Span     int      `json:"span,omitempty"`
	SlugInto string   `json:"slugInto,omitempty"`
	Item     []Field  `json:"item,omitempty"`
}

// Required marks the field as required in the form.
func (f Field) Required() Field {
	f.Must = true
	return f
}

// Text returns a single-line text field.
func Text(name, label string) Field {
	return Field{Name: name, Label: label, Type: "text"}
}

// Textarea returns a multi-line text field.
func Textarea(name, label string) Field {
	return Field{Name: name, Label: label, Type: "textarea"}
}

// Select returns a select field. options are the only accepted values.
func Select(name, label string, options ...Option) Field {
	return Field{Name: name, Label: label, Type: "select", Options: options}
}

// Toggle returns a boolean field.
func Toggle(name, label string) Field {
	return Field{Name: name, Label: label, Type: "toggle"}
}

// Date returns a date field.
func Date(name, label string) Field {
	return Field{Name: name, Label: label, Type: "date"}
}

// Remote returns a searchable select whose options load from source.
func Remote(name, label, source string) Field {
	return Field{Name: name, Label: label, Type: "remote", Source: source}
}

// Buttons returns a single-choice button group.
func Buttons(name, label string, options ...Option) Field {
	return Field{Name: name, Label: label, Type: "buttons", Options: options}
}

// Checks returns a multi-choice checkbox list. The stored value is comma-separated.
func Checks(name, label string, options ...Option) Field {
	return Field{Name: name, Label: label, Type: "checks", Options: options}
}

// Rich returns a rich-text field. The stored value is HTML.
func Rich(name, label string) Field {
	return Field{Name: name, Label: label, Type: "rich"}
}

// Repeater returns a list of rows. Each row uses item fields.
func Repeater(name, label string, item ...Field) Field {
	return Field{Name: name, Label: label, Type: "repeater", Item: item}
}

// WithHelp adds helper text under the input.
func (f Field) WithHelp(text string) Field {
	f.Help = text
	return f
}

// MoneyPrefix shows a currency mark inside the input.
func (f Field) MoneyPrefix() Field {
	f.Prefix = "$"
	return f
}

// Wide makes the field span every column in its section.
func (f Field) Wide() Field {
	f.Span = 2
	return f
}

// FillsSlug copies a slug of this field into target while creating.
func (f Field) FillsSlug(target string) Field {
	f.SlugInto = target
	return f
}

// Node is one block in a form layout: a section, a tab set, or a tab.
type Node struct {
	Kind        string  `json:"kind"`
	Label       string  `json:"label,omitempty"`
	Icon        string  `json:"icon,omitempty"`
	Columns     int     `json:"columns,omitempty"`
	Span        int     `json:"span,omitempty"`
	Collapsible bool    `json:"collapsible,omitempty"`
	Show        string  `json:"show,omitempty"`
	Nodes       []Node  `json:"nodes,omitempty"`
	Fields      []Field `json:"fields,omitempty"`
}

// Section groups fields under a heading. An empty label is an untitled section.
func Section(label string, fields ...Field) Node {
	return Node{Kind: "section", Label: label, Fields: fields, Columns: 1}
}

// Tabs groups tab nodes.
func Tabs(label string, tabs ...Node) Node {
	return Node{Kind: "tabs", Label: label, Nodes: tabs, Span: 3}
}

// Tab is one pane inside Tabs.
func Tab(label, icon string, fields ...Field) Node {
	return Node{Kind: "tab", Label: label, Icon: icon, Fields: fields, Columns: 2}
}

// WithColumns sets how many fields sit on one row.
func (n Node) WithColumns(count int) Node {
	n.Columns = count
	return n
}

// Place sets how many columns of a 3-column page this block occupies.
func (n Node) Place(span int) Node {
	n.Span = span
	return n
}

// Collapse lets the user hide the section body.
func (n Node) Collapse() Node {
	n.Collapsible = true
	return n
}

// OnEdit hides the block on the create page.
func (n Node) OnEdit() Node {
	n.Show = "edit"
	return n
}

// Filter is one control above a resource list.
type Filter struct {
	Name    string   `json:"name"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Options []Option `json:"options,omitempty"`
	Column  string   `json:"-"`
	Op      string   `json:"-"`
}

// SelectFilter matches one column exactly.
func SelectFilter(name, label string, options ...Option) Filter {
	return Filter{Name: name, Label: label, Type: "select", Options: options, Column: name, Op: "="}
}

// DateFrom filters a column from the start of a day.
func DateFrom(name, label, column string) Filter {
	return Filter{Name: name, Label: label, Type: "date", Column: column, Op: ">="}
}

// DateUntil filters a column through the end of a day.
func DateUntil(name, label, column string) Filter {
	return Filter{Name: name, Label: label, Type: "date", Column: column, Op: "<="}
}

// Column is one cell on a resource's list.
type Column struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Type       string `json:"type"`
	Sort       bool   `json:"sortable,omitempty"`
	Toggleable bool   `json:"toggleable,omitempty"`
	Hidden     bool   `json:"hidden,omitempty"`
	Groupable  bool   `json:"groupable,omitempty"`
	End        bool   `json:"alignEnd,omitempty"`
	Primary    bool   `json:"defaultSort,omitempty"`
	search     bool
}

// Col returns a text column.
func Col(name, label string) Column {
	return Column{Name: name, Label: label, Type: "text"}
}

// Sortable allows the column to order the list.
func (c Column) Sortable() Column {
	c.Sort = true
	return c
}

// Searchable includes the column in the list search box.
func (c Column) Searchable() Column {
	c.search = true
	return c
}

// Date formats the column as a timestamp.
func (c Column) Date() Column {
	c.Type = "date"
	return c
}

// Badge renders the column as a short label.
func (c Column) Badge() Column {
	c.Type = "badge"
	return c
}

// Money renders the column as a currency amount.
func (c Column) Money() Column {
	c.Type = "money"
	return c
}

// Icon renders a boolean column as a check or a cross.
func (c Column) Icon() Column {
	c.Type = "icon"
	return c
}

// CanToggle lets the user show or hide the column. hidden starts it hidden.
func (c Column) CanToggle(hidden bool) Column {
	c.Toggleable = true
	c.Hidden = hidden
	return c
}

// CanGroup allows the list to group rows by this column.
func (c Column) CanGroup() Column {
	c.Groupable = true
	c.Sort = true
	return c
}

// AlignEnd right-aligns the cell.
func (c Column) AlignEnd() Column {
	c.End = true
	return c
}

// DefaultSort orders the list by this column until the user picks another.
func (c Column) DefaultSort() Column {
	c.Sort = true
	c.Primary = true
	return c
}
