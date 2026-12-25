// Package ui defines the framework-agnostic Server-Driven UI component AST
// modeled on TailAdmin v4 / Alpine.js v3 / HTMX 2, a deterministic DAG SVG
// layout engine, an Argos ConfigSchema form compiler, and a Cordis-style
// reversible UI Registry for Go and dynamic script plugins.
//
// It preserves 100% AST compatibility with github.com/eslizn/harness/core/seam/ui
// while incrementally adding IM and social management components for Society v2.
package ui

import (
	"github.com/eslizn/society/core/i18n"
)

// Kind identifies one of the TailAdmin-backed Server-Driven UI component types.
type Kind string

const (
	// Layout & Navigation
	KindGrid       Kind = "grid"
	KindCol        Kind = "col"
	KindStack      Kind = "stack"
	KindCard       Kind = "card"
	KindTabs       Kind = "tabs"
	KindAccordion  Kind = "accordion"
	KindBreadcrumb Kind = "breadcrumb"
	KindPagination Kind = "pagination"
	KindStepper    Kind = "stepper"
	KindLink       Kind = "link"
	KindEmptyState Kind = "empty_state"
	KindDivider    Kind = "divider"

	// Metrics & Data Display
	KindStatMetric   Kind = "stat_metric"
	KindBadge        Kind = "badge"
	KindAlert        Kind = "alert"
	KindRibbon       Kind = "ribbon"
	KindNotification Kind = "notification"
	KindSpinner      Kind = "spinner"
	KindSkeleton     Kind = "skeleton"
	KindAvatar       Kind = "avatar"
	KindAvatarGroup  Kind = "avatar_group"
	KindProgress     Kind = "progress"
	KindDescriptions Kind = "descriptions"
	KindTable        Kind = "table"
	KindDataTable    Kind = "data_table"
	KindList         Kind = "list"

	// Charts (Pure-Go SVG)
	KindLineChart   Kind = "line_chart"
	KindBarChart    Kind = "bar_chart"
	KindPieChart    Kind = "pie_chart"
	KindRadialChart Kind = "radial_chart"
	KindRadarChart  Kind = "radar_chart"

	// Forms & Controls
	KindButton      Kind = "button"
	KindButtonGroup Kind = "button_group"
	KindForm        Kind = "form"
	KindInput       Kind = "input"
	KindInputGroup  Kind = "input_group"
	KindSelect      Kind = "select"
	KindMultiSelect Kind = "multi_select"
	KindTextarea    Kind = "textarea"
	KindToggle      Kind = "toggle"
	KindCheckbox    Kind = "checkbox"
	KindRadioGroup  Kind = "radio_group"
	KindDatePicker  Kind = "date_picker"
	KindFileInput   Kind = "file_input"
	KindDropzone    Kind = "dropzone"
	KindSlider      Kind = "slider"
	KindOTPInput    Kind = "otp_input"
	KindCopyBox     Kind = "copy_box"

	// Overlays, Media & Feedback
	KindModal     Kind = "modal"
	KindDrawer    Kind = "drawer"
	KindDropdown  Kind = "dropdown"
	KindTooltip   Kind = "tooltip"
	KindPopover   Kind = "popover"
	KindCarousel  Kind = "carousel"
	KindImageGrid Kind = "image_grid"
	KindVideo     Kind = "video"
	KindCountdown Kind = "countdown"

	// App Pages & Cards
	KindCalendar        Kind = "calendar"
	KindPricing         Kind = "pricing"
	KindIntegrationCard Kind = "integration_card"
	KindFileCard        Kind = "file_card"
	KindProfileCard     Kind = "profile_card"
	KindInvoice         Kind = "invoice"

	// AI Agent Harness Specialized Views
	KindChatWorkspace  Kind = "chat_workspace"
	KindChatTrajectory Kind = "chat_trajectory"
	KindKanban         Kind = "kanban"
	KindTimeline       Kind = "timeline"
	KindCodeBlock      Kind = "code_block"
	KindDiffViewer     Kind = "diff_viewer"
	KindDAGGraph       Kind = "dag_graph"

	// Escape Hatches (No Ceiling)
	KindHTMLFragment  Kind = "html_fragment"
	KindSandboxIsland Kind = "sandbox_island"
)

// HarnessKinds returns the 72 canonical Harness TailAdmin SDUI component kinds in order.
func HarnessKinds() []Kind {
	return []Kind{
		// Layout & Navigation (12)
		KindGrid, KindCol, KindStack, KindCard, KindTabs, KindAccordion,
		KindBreadcrumb, KindPagination, KindStepper, KindLink, KindEmptyState, KindDivider,
		// Metrics & Data Display (14)
		KindStatMetric, KindBadge, KindAlert, KindRibbon, KindNotification, KindSpinner, KindSkeleton,
		KindAvatar, KindAvatarGroup, KindProgress, KindDescriptions, KindTable, KindDataTable, KindList,
		// Charts (5)
		KindLineChart, KindBarChart, KindPieChart, KindRadialChart, KindRadarChart,
		// Forms & Controls (17)
		KindButton, KindButtonGroup, KindForm, KindInput, KindInputGroup, KindSelect, KindMultiSelect,
		KindTextarea, KindToggle, KindCheckbox, KindRadioGroup, KindDatePicker, KindFileInput,
		KindDropzone, KindSlider, KindOTPInput, KindCopyBox,
		// Overlays, Media & Feedback (9)
		KindModal, KindDrawer, KindDropdown, KindTooltip, KindPopover,
		KindCarousel, KindImageGrid, KindVideo, KindCountdown,
		// App Pages & Cards (6)
		KindCalendar, KindPricing, KindIntegrationCard, KindFileCard, KindProfileCard, KindInvoice,
		// AI Agent Harness Views (7)
		KindChatWorkspace, KindChatTrajectory, KindKanban, KindTimeline,
		KindCodeBlock, KindDiffViewer, KindDAGGraph,
		// Escape Hatches (2)
		KindHTMLFragment, KindSandboxIsland,
	}
}

// AllKinds returns every registered TailAdmin + Society v2 Server-Driven UI component kind in canonical order.
func AllKinds() []Kind {
	base := HarnessKinds()
	ext := SocietyKinds()
	out := make([]Kind, 0, len(base)+len(ext))
	out = append(out, base...)
	out = append(out, ext...)
	return out
}

// ActionRef binds a UI control to a plugin action invoked via HTMX POST.
type ActionRef struct {
	Plugin  string            `json:"plugin"`
	Action  string            `json:"action"`
	Params  map[string]string `json:"params,omitempty"`
	Target  string            `json:"target,omitempty"`  // e.g. "#ui-overlay", "#main-view"
	Swap    string            `json:"swap,omitempty"`    // e.g. "innerHTML", "outerHTML"
	Include string            `json:"include,omitempty"` // CSS selector for hx-include
	Confirm i18n.Text         `json:"confirm,omitempty"` // optional confirmation dialog text
}

// Node is the unified JSON-serializable & Go-typed UI component node.
// Only fields relevant to Kind are populated.
type Node struct {
	Kind Kind   `json:"type"`
	ID   string `json:"id,omitempty"`

	// Layout & container fields
	Cols      int    `json:"cols,omitempty"`
	Span      int    `json:"span,omitempty"`
	LgSpan    int    `json:"lg_span,omitempty"`
	XlSpan    int    `json:"xl_span,omitempty"`
	Direction string `json:"direction,omitempty"` // "row" | "col"
	Gap       int    `json:"gap,omitempty"`
	Align     string `json:"align,omitempty"`
	Class     string `json:"class,omitempty"`
	NoPadding bool   `json:"no_padding,omitempty"`
	Width     string `json:"width,omitempty"`

	// Common text / semantic fields
	Title       i18n.Text `json:"title,omitempty"`
	Subtitle    i18n.Text `json:"subtitle,omitempty"`
	Label       i18n.Text `json:"label,omitempty"`
	Description i18n.Text `json:"description,omitempty"`
	Message     i18n.Text `json:"message,omitempty"`
	Value       string    `json:"value,omitempty"`
	Icon        string    `json:"icon,omitempty"`
	Tone        string    `json:"tone,omitempty"`    // "brand"|"success"|"error"|"warning"|"info"|"gray"
	Variant     string    `json:"variant,omitempty"` // button/badge variant
	Style       string    `json:"style,omitempty"`   // badge: "light"|"solid"|"ghost"
	Size        string    `json:"size,omitempty"`    // "sm"|"md"|"lg"
	Href        string    `json:"href,omitempty"`
	LinkText    i18n.Text `json:"link_text,omitempty"`
	LinkHref    string    `json:"link_href,omitempty"`
	Disabled    bool      `json:"disabled,omitempty"`

	// Child node slots
	Badge    *Node  `json:"badge,omitempty"`
	Actions  []Node `json:"actions,omitempty"`
	Body     []Node `json:"body,omitempty"`
	Children []Node `json:"children,omitempty"`
	Footer   []Node `json:"footer,omitempty"`

	// Action & overlay targets
	Action       *ActionRef `json:"action,omitempty"`
	ModalTarget  string     `json:"modal_target,omitempty"`
	DrawerTarget string     `json:"drawer_target,omitempty"`

	// StatMetric / Progress
	Trend       string    `json:"trend,omitempty"`
	TrendDir    string    `json:"trend_dir,omitempty"` // "up"|"down"|"flat"
	Hint        i18n.Text `json:"hint,omitempty"`
	CurrentText string    `json:"current_text,omitempty"`
	Percent     int       `json:"percent,omitempty"`

	// Avatar / AvatarGroup
	Name     string       `json:"name,omitempty"`
	Initials string       `json:"initials,omitempty"`
	Src      string       `json:"src,omitempty"`
	Status   string       `json:"status,omitempty"` // "online"|"busy"|"offline"|""
	Avatars  []AvatarSpec `json:"avatars,omitempty"`
	Max      int          `json:"max,omitempty"`

	// Structured collections
	Tabs        []TabItem        `json:"tabs,omitempty"`
	Accordions  []AccordionItem  `json:"accordions,omitempty"`
	Breadcrumbs []BreadcrumbItem `json:"breadcrumbs,omitempty"`
	DescItems   []DescItem       `json:"desc_items,omitempty"`
	Columns     []TableCol       `json:"columns,omitempty"`
	Rows        [][]TableCell    `json:"rows,omitempty"`
	Searchable  bool             `json:"searchable,omitempty"`
	ListItems   []ListItem       `json:"list_items,omitempty"`
	MenuItems   []DropdownItem   `json:"menu_items,omitempty"`

	// Form & input fields
	FieldName   string         `json:"field_name,omitempty"`
	InputType   string         `json:"input_type,omitempty"` // "text"|"password"|"number"|"email"
	Placeholder i18n.Text      `json:"placeholder,omitempty"`
	State       string         `json:"state,omitempty"` // "default"|"error"|"success"
	ReadOnly    bool           `json:"read_only,omitempty"`
	Required    bool           `json:"required,omitempty"`
	Checked     bool           `json:"checked,omitempty"`
	RowsCount   int            `json:"rows_count,omitempty"`
	Accept      string         `json:"accept,omitempty"`
	Options     []SelectOption `json:"options,omitempty"`
	Fields      []Node         `json:"fields,omitempty"`
	SubmitLabel i18n.Text      `json:"submit_label,omitempty"`
	CancelLabel i18n.Text      `json:"cancel_label,omitempty"`

	// AI Agent Harness views
	SessionID  string           `json:"session_id,omitempty"`
	Mode       string           `json:"mode,omitempty"`
	Steps      []TrajectoryStep `json:"steps,omitempty"`
	KanbanCols []KanbanColumn   `json:"kanban_cols,omitempty"`
	Timeline   []TimelineItem   `json:"timeline,omitempty"`
	Language   string           `json:"language,omitempty"`
	Code       string           `json:"code,omitempty"`
	FileName   string           `json:"file_name,omitempty"`
	StatsAdd   int              `json:"stats_add,omitempty"`
	StatsDel   int              `json:"stats_del,omitempty"`
	Hunks      []DiffHunk       `json:"hunks,omitempty"`
	DiffText   string           `json:"diff_text,omitempty"`
	DAGNodes   []DAGNode        `json:"dag_nodes,omitempty"`
	DAGEdges   []DAGEdge        `json:"dag_edges,omitempty"`

	// Escape hatches
	HTML   string `json:"html,omitempty"`
	SrcDoc string `json:"src_doc,omitempty"`
	Height string `json:"height,omitempty"`

	// Extended TailAdmin UI Elements, Forms, Charts & App Views
	Ribbon         *RibbonSpec        `json:"ribbon,omitempty"`
	TrailingIcon   string             `json:"trailing_icon,omitempty"`
	Dismissible    bool               `json:"dismissible,omitempty"`
	External       bool               `json:"external,omitempty"`
	Underline      bool               `json:"underline,omitempty"`
	Placement      string             `json:"placement,omitempty"`
	PrefixText     string             `json:"prefix_text,omitempty"`
	SuffixText     string             `json:"suffix_text,omitempty"`
	Trailing       *Node              `json:"trailing,omitempty"`
	Values         []string           `json:"values,omitempty"`
	Min            float64            `json:"min,omitempty"`
	MaxFloat       float64            `json:"max_float,omitempty"`
	Step           float64            `json:"step,omitempty"`
	FloatVal       float64            `json:"float_val,omitempty"`
	Unit           string             `json:"unit,omitempty"`
	Digits         int                `json:"digits,omitempty"`
	Masked         bool               `json:"masked,omitempty"`
	Page           int                `json:"page,omitempty"`
	PageSize       int                `json:"page_size,omitempty"`
	TotalItems     int                `json:"total_items,omitempty"`
	HrefPattern    string             `json:"href_pattern,omitempty"`
	FilterTags     []string           `json:"filter_tags,omitempty"`
	Selectable     bool               `json:"selectable,omitempty"`
	Categories     []string           `json:"categories,omitempty"`
	Axes           []string           `json:"axes,omitempty"`
	Series         []ChartSeries      `json:"series,omitempty"`
	Slices         []PieSlice         `json:"slices,omitempty"`
	Area           bool               `json:"area,omitempty"`
	Horizontal     bool               `json:"horizontal,omitempty"`
	Stacked        bool               `json:"stacked,omitempty"`
	Donut          bool               `json:"donut,omitempty"`
	CenterLabel    string             `json:"center_label,omitempty"`
	CenterValue    string             `json:"center_value,omitempty"`
	StepperItems   []StepperItem      `json:"stepper_items,omitempty"`
	Slides         []CarouselSlide    `json:"slides,omitempty"`
	Images         []ImageItem        `json:"images,omitempty"`
	Poster         string             `json:"poster,omitempty"`
	AspectRatio    string             `json:"aspect_ratio,omitempty"`
	Days           int                `json:"days,omitempty"`
	Hours          int                `json:"hours,omitempty"`
	Minutes        int                `json:"minutes,omitempty"`
	Seconds        int                `json:"seconds,omitempty"`
	CalendarMonth  string             `json:"calendar_month,omitempty"`
	StartWeekday   int                `json:"start_weekday,omitempty"`
	DaysInMonth    int                `json:"days_in_month,omitempty"`
	Today          int                `json:"today,omitempty"`
	CalendarEvents []CalendarEvent    `json:"calendar_events,omitempty"`
	Plans          []PricingPlan      `json:"plans,omitempty"`
	UsedText       string             `json:"used_text,omitempty"`
	TotalText      string             `json:"total_text,omitempty"`
	AvatarSpec     *AvatarSpec        `json:"avatar_spec,omitempty"`
	RoleText       string             `json:"role_text,omitempty"`
	Location       string             `json:"location,omitempty"`
	Tags           []string           `json:"tags,omitempty"`
	InvoiceID      string             `json:"invoice_id,omitempty"`
	IssuedAt       string             `json:"issued_at,omitempty"`
	BilledTo       string             `json:"billed_to,omitempty"`
	InvoiceItems   []InvoiceLine      `json:"invoice_items,omitempty"`
	Subtotal       string             `json:"subtotal,omitempty"`
	Tax            string             `json:"tax,omitempty"`
	Total          string             `json:"total,omitempty"`
	ChatWorkspace  *ChatWorkspaceSpec `json:"chat_workspace,omitempty"`

	// Society v2 IM & Social Management Extension Fields
	CapabilityItems []CapabilityMatrixItem `json:"capability_items,omitempty"`
	QRAuth          *QRAuthSpec            `json:"qr_auth,omitempty"`
	ActivityItems   []ActivityFeedItem     `json:"activity_items,omitempty"`
	Permissions     []PermissionBadgeItem  `json:"permissions,omitempty"`
	PublishPreview  *PublishPreviewSpec    `json:"publish_preview,omitempty"`
}

// RibbonSpec describes a TailAdmin decorative ribbon overlay on a card.
type RibbonSpec struct {
	Text    i18n.Text `json:"text"`
	Tone    string    `json:"tone,omitempty"`    // "brand"|"success"|"warning"|"error"|"info"
	Variant string    `json:"variant,omitempty"` // "filled"|"corner"|"rounded"
}

// ChartSeries holds a single series inside Line, Bar, or Radar SVG charts.
type ChartSeries struct {
	Name   string    `json:"name"`
	Tone   string    `json:"tone,omitempty"`
	Values []float64 `json:"values"`
}

// PieSlice holds a single slice inside Pie/Donut SVG charts.
type PieSlice struct {
	Label i18n.Text `json:"label"`
	Value float64   `json:"value"`
	Tone  string    `json:"tone,omitempty"`
}

// StepperItem represents a single step inside KindStepper.
type StepperItem struct {
	Title    i18n.Text `json:"title"`
	Subtitle i18n.Text `json:"subtitle,omitempty"`
	Status   string    `json:"status,omitempty"` // "done"|"current"|"pending"
}

// CarouselSlide represents a single slide inside KindCarousel.
type CarouselSlide struct {
	Title    i18n.Text `json:"title"`
	Subtitle i18n.Text `json:"subtitle,omitempty"`
	Badge    string    `json:"badge,omitempty"`
	ImageSrc string    `json:"image_src,omitempty"`
	Tone     string    `json:"tone,omitempty"`
	Body     []Node    `json:"body,omitempty"`
}

// ImageItem represents an image tile inside KindImageGrid.
type ImageItem struct {
	Src     string    `json:"src,omitempty"`
	Alt     string    `json:"alt,omitempty"`
	Caption i18n.Text `json:"caption,omitempty"`
}

// CalendarEvent represents a scheduled entry on KindCalendar.
type CalendarEvent struct {
	Day   int    `json:"day"`
	Title string `json:"title"`
	Time  string `json:"time,omitempty"`
	Tone  string `json:"tone,omitempty"`
}

// PricingPlan describes a single tier card inside KindPricing.
type PricingPlan struct {
	Name        i18n.Text `json:"name"`
	Description i18n.Text `json:"description,omitempty"`
	Price       string    `json:"price"`
	Period      string    `json:"period,omitempty"`
	Badge       string    `json:"badge,omitempty"`
	Featured    bool      `json:"featured,omitempty"`
	Features    []string  `json:"features,omitempty"`
	CTA         *Node     `json:"cta,omitempty"`
}

// InvoiceLine represents an itemized row in KindInvoice.
type InvoiceLine struct {
	Name      string `json:"name"`
	Qty       string `json:"qty"`
	UnitPrice string `json:"unit_price"`
	Amount    string `json:"amount"`
}

// ChatWorkspaceSpec configures the mainstream interactive AI Agent Chat workspace.
type ChatWorkspaceSpec struct {
	SessionID       string            `json:"session_id,omitempty"`
	SessionTitle    string            `json:"session_title,omitempty"`
	Mode            string            `json:"mode,omitempty"`
	ActiveModelID   string            `json:"active_model_id,omitempty"`
	ModelLabel      string            `json:"model_label,omitempty"`
	ActiveSkill     string            `json:"active_skill,omitempty"`
	SearchQuery     string            `json:"search_query,omitempty"`
	DraftText       string            `json:"draft_text,omitempty"`
	ThinkingEnabled bool              `json:"thinking_enabled,omitempty"`
	IsNew           bool              `json:"is_new,omitempty"`
	Models          []ChatModelOption `json:"models,omitempty"`
	Sessions        []ChatSessionItem `json:"sessions,omitempty"`
	Skills          []string          `json:"skills,omitempty"`
	StarterPrompts  []StarterPrompt   `json:"starter_prompts,omitempty"`
	SearchHits      []ChatSearchHit   `json:"search_hits,omitempty"`
	Steps           []TrajectoryStep  `json:"steps,omitempty"`
	SendAction      *ActionRef        `json:"send_action,omitempty"`
	NewChatHref     string            `json:"new_chat_href,omitempty"`
}

// ChatModelOption represents a selectable model inside the chat composer dropdown.
type ChatModelOption struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	Protocol         string `json:"protocol,omitempty"`
	Ready            bool   `json:"ready,omitempty"`
	IsDefault        bool   `json:"is_default,omitempty"`
	SupportsThinking bool   `json:"supports_thinking,omitempty"`
}

// ChatSessionItem represents one row in the left chat session history rail.
type ChatSessionItem struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Mode       string `json:"mode,omitempty"`
	EventCount int64  `json:"event_count,omitempty"`
	IsFork     bool   `json:"is_fork,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
	Href       string `json:"href,omitempty"`
}

// StarterPrompt renders a clickable welcome suggestion card on an empty chat.
type StarterPrompt struct {
	Icon        string    `json:"icon,omitempty"`
	Title       i18n.Text `json:"title"`
	Description i18n.Text `json:"description,omitempty"`
	Prompt      string    `json:"prompt"`
	Mode        string    `json:"mode,omitempty"`
}

// ChatSearchHit displays an FTS5 hit inside the chat sidebar rail.
type ChatSearchHit struct {
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
	Kind      string `json:"kind"`
	Snippet   string `json:"snippet"`
}

// TabItem represents a single tab pane inside KindTabs.
type TabItem struct {
	ID      string    `json:"id"`
	Label   i18n.Text `json:"label"`
	Icon    string    `json:"icon,omitempty"`
	Badge   string    `json:"badge,omitempty"`
	Content []Node    `json:"content,omitempty"`
}

// AccordionItem represents a collapsible section inside KindAccordion.
type AccordionItem struct {
	ID      string    `json:"id"`
	Title   i18n.Text `json:"title"`
	Content []Node    `json:"content,omitempty"`
	Open    bool      `json:"open,omitempty"`
}

// BreadcrumbItem represents a link segment inside KindBreadcrumb.
type BreadcrumbItem struct {
	Label i18n.Text `json:"label"`
	Href  string    `json:"href,omitempty"`
}

// AvatarSpec describes an avatar entry.
type AvatarSpec struct {
	Name     string `json:"name"`
	Initials string `json:"initials,omitempty"`
	Src      string `json:"src,omitempty"`
	Status   string `json:"status,omitempty"`
	Tone     string `json:"tone,omitempty"`
}

// DescItem represents a label/value entry in KindDescriptions.
type DescItem struct {
	Label i18n.Text `json:"label"`
	Value string    `json:"value,omitempty"`
	Node  *Node     `json:"node,omitempty"`
}

// TableCol describes a column header in KindTable / KindDataTable.
type TableCol struct {
	Key      string    `json:"key"`
	Label    i18n.Text `json:"label"`
	Align    string    `json:"align,omitempty"` // "left"|"center"|"right"
	Sortable bool      `json:"sortable,omitempty"`
}

// TableCell holds either plain text, a sub-node, or an avatar/user cell.
type TableCell struct {
	Text     string      `json:"text,omitempty"`
	Subtitle string      `json:"subtitle,omitempty"`
	Label    i18n.Text   `json:"label,omitempty"`
	Node     *Node       `json:"node,omitempty"`
	Avatar   *AvatarSpec `json:"avatar,omitempty"`
	Code     bool        `json:"code,omitempty"`
}

// ListItem represents an item in KindList.
type ListItem struct {
	Title     i18n.Text   `json:"title"`
	Subtitle  i18n.Text   `json:"subtitle,omitempty"`
	Icon      string      `json:"icon,omitempty"`
	Avatar    *AvatarSpec `json:"avatar,omitempty"`
	Badge     *Node       `json:"badge,omitempty"`
	Checkable bool        `json:"checkable,omitempty"`
	Checked   bool        `json:"checked,omitempty"`
	Trailing  *Node       `json:"trailing,omitempty"`
	Href      string      `json:"href,omitempty"`
}

// DropdownItem represents a menu option inside KindDropdown.
type DropdownItem struct {
	Label  i18n.Text  `json:"label"`
	Href   string     `json:"href,omitempty"`
	Action *ActionRef `json:"action,omitempty"`
	Tone   string     `json:"tone,omitempty"`
}

// SelectOption represents a choice inside KindSelect / KindMultiSelect / KindRadioGroup.
type SelectOption struct {
	Value string    `json:"value"`
	Label i18n.Text `json:"label"`
}

// TrajectoryStep represents one event-sourced turn step inside KindChatTrajectory / KindChatWorkspace.
type TrajectoryStep struct {
	StepID           string         `json:"step_id"`
	Seq              int64          `json:"seq,omitempty"`
	Role             string         `json:"role"` // "user"|"assistant"|"system"
	Time             string         `json:"time,omitempty"`
	Content          string         `json:"content,omitempty"`
	Reasoning        string         `json:"reasoning,omitempty"`
	ThinkingDuration string         `json:"thinking_duration,omitempty"`
	PTCCode          string         `json:"ptc_code,omitempty"`
	Attempts         int            `json:"attempts,omitempty"`
	Tokens           int            `json:"tokens,omitempty"`
	ModelID          string         `json:"model_id,omitempty"`
	ModelLabel       string         `json:"model_label,omitempty"`
	ToolCalls        []ToolCallView `json:"tool_calls,omitempty"`
	ForkAction       *ActionRef     `json:"fork_action,omitempty"`
	RegenerateAction *ActionRef     `json:"regenerate_action,omitempty"`
}

// ToolCallView renders a tool invocation and checks Registry for custom
// "session.tool_card.<name>" plugin slot renderers before falling back to JSON.
type ToolCallView struct {
	CallID     string         `json:"call_id"`
	ToolName   string         `json:"tool_name"`
	Status     string         `json:"status"` // "ok"|"error"|"running"|"pending"
	LatencyMS  int            `json:"latency_ms,omitempty"`
	InputJSON  string         `json:"input_json,omitempty"`
	OutputJSON string         `json:"output_json,omitempty"`
	OutputData map[string]any `json:"output_data,omitempty"`
}

// KanbanColumn represents a Swarm task board lane.
type KanbanColumn struct {
	ID        string       `json:"id"`
	Title     i18n.Text    `json:"title"`
	BadgeTone string       `json:"badge_tone,omitempty"`
	Cards     []KanbanCard `json:"cards,omitempty"`
}

// KanbanCard represents a task inside a KanbanColumn.
type KanbanCard struct {
	ID       string      `json:"id"`
	Title    i18n.Text   `json:"title"`
	Subtitle i18n.Text   `json:"subtitle,omitempty"`
	Priority string      `json:"priority,omitempty"` // "high"|"medium"|"low"
	Tags     []string    `json:"tags,omitempty"`
	Assignee *AvatarSpec `json:"assignee,omitempty"`
	Action   *ActionRef  `json:"action,omitempty"`
}

// TimelineItem represents a chronological event in KindTimeline.
type TimelineItem struct {
	Time     string    `json:"time"`
	Title    i18n.Text `json:"title"`
	Subtitle i18n.Text `json:"subtitle,omitempty"`
	Tone     string    `json:"tone,omitempty"`
	Badges   []Node    `json:"badges,omitempty"`
	Body     []Node    `json:"body,omitempty"`
}

// DiffHunk represents a contiguous hunk inside KindDiffViewer.
type DiffHunk struct {
	Header string     `json:"header"`
	Lines  []DiffLine `json:"lines"`
}

// DiffLine represents a single line inside a DiffHunk.
type DiffLine struct {
	Kind   string `json:"kind"` // "ctx"|"add"|"del"
	OldNum int    `json:"old_num,omitempty"`
	NewNum int    `json:"new_num,omitempty"`
	Text   string `json:"text"`
}

// DAGNode represents a node in KindDAGGraph.
type DAGNode struct {
	ID     string     `json:"id"`
	Label  i18n.Text  `json:"label"`
	Kind   string     `json:"kind,omitempty"`   // "trigger"|"tool"|"llm"|"subagent"|"approval"|"switch"|"output"
	Status string     `json:"status,omitempty"` // "done"|"running"|"waiting"|"pending"|"failed"
	Action *ActionRef `json:"action,omitempty"`
}

// DAGEdge connects two DAGNodes.
type DAGEdge struct {
	From  string    `json:"from"`
	To    string    `json:"to"`
	Label i18n.Text `json:"label,omitempty"`
}
