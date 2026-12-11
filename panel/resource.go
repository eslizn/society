package panel

import (
	"context"
	"fmt"
	"strings"

	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/web"
)

const (
	// ViewAny is the ability to list a resource.
	ViewAny = "viewAny"
	// Create is the ability to store a resource.
	Create = "create"
	// Update is the ability to change a resource.
	Update = "update"
	// Delete is the ability to remove a resource.
	Delete = "delete"
)

// Resource is a model the panel can list and edit. Create one with Model.
type Resource interface {
	validate() error
	meta() Meta
	badge(context.Context) (string, error)
	index(p *Panel, r *web.Request) *web.Response
	create(p *Panel, r *web.Request) *web.Response
	store(p *Panel, r *web.Request) *web.Response
	edit(p *Panel, r *web.Request) *web.Response
	update(p *Panel, r *web.Request) *web.Response
	destroy(p *Panel, r *web.Request) *web.Response
}

// Model registers model T. F is the pointer type of the form, such as
// *PostForm. The form's Rules method validates the request, and Apply copies
// the allowed fields onto T.
func Model[T any, F interface {
	*E
	form[T]
}, E any](meta Meta) *modelResource[T, F, E] {
	return &modelResource[T, F, E]{about: meta}
}

// form is the form struct's pointer methods.
type form[T any] interface {
	Apply(*T)
}

type modelResource[T any, F interface {
	*E
	form[T]
}, E any] struct {
	about   Meta
	fields  []Field
	layout  []Node
	columns []Column
	filters []Filter
	stats   func(context.Context) ([]Stat, error)
	count   func(context.Context) (string, error)
	can     func(context.Context, string, *T) error
}

// Fields sets the create and edit form, in display order.
func (m *modelResource[T, F, E]) Fields(fields ...Field) *modelResource[T, F, E] {
	m.fields = fields
	return m
}

// Form sets a sectioned layout. The fields inside it are the saved inputs.
func (m *modelResource[T, F, E]) Form(nodes ...Node) *modelResource[T, F, E] {
	m.layout = nodes
	m.fields = fieldsIn(nodes)
	return m
}

// Columns sets the list, in display order.
func (m *modelResource[T, F, E]) Columns(columns ...Column) *modelResource[T, F, E] {
	m.columns = columns
	return m
}

// Filters sets the controls above the list.
func (m *modelResource[T, F, E]) Filters(filters ...Filter) *modelResource[T, F, E] {
	m.filters = filters
	return m
}

// Stats supplies the cards above the list. The function runs on each visit.
func (m *modelResource[T, F, E]) Stats(load func(context.Context) ([]Stat, error)) *modelResource[T, F, E] {
	m.stats = load
	return m
}

// Badge sets the sidebar count. An empty string hides it.
func (m *modelResource[T, F, E]) Badge(load func(context.Context) (string, error)) *modelResource[T, F, E] {
	m.count = load
	return m
}

func (m *modelResource[T, F, E]) badge(ctx context.Context) (string, error) {
	if m.count == nil {
		return "", nil
	}

	return m.count(ctx)
}

// Can decides each ability. A nil record is the list or create page.
// Without Can, any signed-in user may manage the resource.
func (m *modelResource[T, F, E]) Can(decide func(context.Context, string, *T) error) *modelResource[T, F, E] {
	m.can = decide
	return m
}

func (m *modelResource[T, F, E]) validate() error {
	if !identifier.MatchString(m.about.Key) || m.about.Key == "login" || m.about.Key == "logout" {
		return fmt.Errorf("panel: resource key %q must be a lowercase identifier other than login or logout", m.about.Key)
	}
	if m.about.Label == "" {
		m.about.Label = m.about.Key
	}
	if m.about.Singular == "" {
		m.about.Singular = m.about.Label
	}
	if len(m.fields) == 0 || len(m.columns) == 0 {
		return fmt.Errorf("panel: resource %q needs fields and columns", m.about.Key)
	}
	for _, field := range m.fields {
		if !identifier.MatchString(field.Name) {
			return fmt.Errorf("panel: resource %q field %q is not an identifier", m.about.Key, field.Name)
		}
	}
	for _, column := range m.columns {
		if !identifier.MatchString(column.Name) {
			return fmt.Errorf("panel: resource %q column %q is not an identifier", m.about.Key, column.Name)
		}
	}

	return nil
}

func (m *modelResource[T, F, E]) meta() Meta {
	return m.about
}

type descriptor struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Singular string   `json:"singular"`
	Fields   []Field  `json:"fields"`
	Columns  []Column `json:"columns"`
	Filters  []Filter `json:"filters,omitempty"`
	Layout   []Node   `json:"layout,omitempty"`
}

func (m *modelResource[T, F, E]) descriptor() descriptor {
	return descriptor{
		Key:      m.about.Key,
		Label:    m.about.Label,
		Singular: m.about.Singular,
		Fields:   m.fields,
		Columns:  m.columns,
		Filters:  m.filters,
		Layout:   m.layout,
	}
}

type listQuery struct {
	Search    string `json:"search"`
	Sort      string `json:"sort"`
	Direction string `json:"direction"`
	Group     string `json:"group"`
}

type listState struct {
	Search    string            `json:"search"`
	Sort      string            `json:"sort"`
	Direction string            `json:"direction"`
	Filters   map[string]string `json:"filters,omitempty"`
	Group     string            `json:"group,omitempty"`
}

func (m *modelResource[T, F, E]) index(p *Panel, r *web.Request) *web.Response {
	if denied := m.authorize(r, ViewAny, nil); denied != nil {
		return denied
	}

	query, err := r.Query[listQuery]()
	if err != nil {
		return web.Fail(err)
	}

	records := model.Query[T]()
	if search := strings.TrimSpace(query.Search); search != "" {
		pattern := "%" + escapeLike(search) + "%"
		columns := m.searchable()
		if len(columns) > 0 {
			records = records.WhereGroup(func(q *model.Builder[T]) *model.Builder[T] {
				for i, column := range columns {
					if i == 0 {
						q = q.WhereLike(column, pattern, false)
						continue
					}
					q = q.OrWhereLike(column, pattern, false)
				}

				return q
			})
		}
	}

	chosen := map[string]string{}
	for _, filter := range m.filters {
		value := strings.TrimSpace(r.URL.Query().Get(filter.Name))
		if value == "" {
			continue
		}
		chosen[filter.Name] = value
		column := filter.Column
		if column == "" {
			column = filter.Name
		}
		op := filter.Op
		if op == "" {
			op = "="
		}
		bound := value
		if filter.Type == "date" && op == "<=" && len(value) == len("2006-01-02") {
			bound += " 23:59:59"
		}
		records = records.Where(column, op, bound)
	}

	state := listState{Search: strings.TrimSpace(query.Search), Filters: chosen}
	sort, direction, explicit := m.order(query)
	if group := m.groupColumn(query.Group); group != "" {
		state.Group = group
		records = records.OrderBy(group)
	}
	if direction == "asc" {
		records = records.OrderBy(sort)
	} else {
		records = records.OrderByDesc(sort)
	}
	if sort != "id" {
		records = records.OrderBy("id")
	}
	if explicit {
		state.Sort = sort
		state.Direction = direction
	}

	page, err := records.Paginate(r, r.Page(10))
	if err != nil {
		return web.Fail(err)
	}

	props := inertia.Props{
		"resource": m.descriptor(),
		"records":  page.WithQueryString(),
		"query":    state,
	}
	if m.stats != nil {
		stats, err := m.stats(r)
		if err != nil {
			return web.Fail(err)
		}
		props["stats"] = stats
	}

	return p.render(r, "Panel/Resources/Index", m.about.Label, props)
}

func (m *modelResource[T, F, E]) order(query listQuery) (column, direction string, explicit bool) {
	direction = "desc"
	if query.Direction == "asc" {
		direction = "asc"
	}
	for _, candidate := range m.columns {
		if candidate.Sort && candidate.Name == query.Sort {
			return candidate.Name, direction, true
		}
	}

	for _, candidate := range m.columns {
		if candidate.Primary {
			return candidate.Name, "desc", false
		}
	}

	return "id", "desc", false
}

func (m *modelResource[T, F, E]) groupColumn(name string) string {
	for _, candidate := range m.columns {
		if candidate.Groupable && candidate.Name == name {
			return candidate.Name
		}
	}

	return ""
}

func (m *modelResource[T, F, E]) searchable() []string {
	var columns []string
	for _, column := range m.columns {
		if column.search {
			columns = append(columns, column.Name)
		}
	}

	return columns
}

func (m *modelResource[T, F, E]) create(p *Panel, r *web.Request) *web.Response {
	if denied := m.authorize(r, Create, nil); denied != nil {
		return denied
	}

	return p.render(r, "Panel/Resources/Create", "Create "+m.about.Singular, inertia.Props{
		"resource": m.descriptor(),
	})
}

func (m *modelResource[T, F, E]) store(p *Panel, r *web.Request) *web.Response {
	if denied := m.authorize(r, Create, nil); denied != nil {
		return denied
	}

	form, err := r.Validate[E]()
	if err != nil {
		return web.Fail(err)
	}

	var record T
	F(&form).Apply(&record)
	if err := model.Create(r, &record); err != nil {
		return web.Fail(err)
	}
	if err := saveRelated(r, F(&form), &record); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", m.about.Singular+" created.")

	return web.RedirectRoute("panel.resources.index", "resource", m.about.Key)
}

func (m *modelResource[T, F, E]) edit(p *Panel, r *web.Request) *web.Response {
	record, err := model.Find[T](r, r.PathValue("record"))
	if err != nil {
		return web.Fail(err)
	}
	if denied := m.authorize(r, Update, &record); denied != nil {
		return denied
	}

	return p.render(r, "Panel/Resources/Edit", "Edit "+m.about.Singular, inertia.Props{
		"resource": m.descriptor(),
		"record":   record,
	})
}

func (m *modelResource[T, F, E]) update(p *Panel, r *web.Request) *web.Response {
	record, err := model.Find[T](r, r.PathValue("record"))
	if err != nil {
		return web.Fail(err)
	}
	if denied := m.authorize(r, Update, &record); denied != nil {
		return denied
	}

	form, err := r.Validate[E]()
	if err != nil {
		return web.Fail(err)
	}
	F(&form).Apply(&record)
	if err := model.Save(r, &record); err != nil {
		return web.Fail(err)
	}
	if err := saveRelated(r, F(&form), &record); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", m.about.Singular+" saved.")

	return web.RedirectRoute("panel.resources.index", "resource", m.about.Key)
}

func (m *modelResource[T, F, E]) destroy(p *Panel, r *web.Request) *web.Response {
	record, err := model.Find[T](r, r.PathValue("record"))
	if err != nil {
		return web.Fail(err)
	}
	if denied := m.authorize(r, Delete, &record); denied != nil {
		return denied
	}
	if err := model.Delete(r, &record); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", m.about.Singular+" deleted.")

	return web.RedirectRoute("panel.resources.index", "resource", m.about.Key)
}

func (m *modelResource[T, F, E]) authorize(r *web.Request, ability string, record *T) *web.Response {
	if m.can == nil {
		return nil
	}
	if err := m.can(r, ability, record); err != nil {
		return web.Fail(err)
	}

	return nil
}

type relatedSaver[T any] interface {
	SaveRelated(context.Context, *T) error
}

func saveRelated[T any, F any](ctx context.Context, form F, record *T) error {
	saver, ok := any(form).(relatedSaver[T])
	if !ok {
		return nil
	}

	return saver.SaveRelated(ctx, record)
}

func fieldsIn(nodes []Node) []Field {
	var fields []Field
	for _, node := range nodes {
		fields = append(fields, node.Fields...)
		fields = append(fields, fieldsIn(node.Nodes)...)
	}

	return fields
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}
