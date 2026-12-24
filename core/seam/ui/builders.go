package ui

import (
	"strconv"
	"strings"

	"github.com/eslizn/society/core/i18n"
)

// T is a convenience alias for i18n.T inside Go UI builders.
func T(key string, args ...any) i18n.Text { return i18n.T(key, args...) }

// S is a convenience alias for i18n.S inside Go UI builders.
func S(literal string) i18n.Text { return i18n.S(literal) }

// L is a convenience alias for i18n.L inside Go UI builders.
func L(locales map[string]string) i18n.Text { return i18n.L(locales) }

func Grid(cols, gap int, children ...Node) Node {
	if cols <= 0 {
		cols = 12
	}
	if gap <= 0 {
		gap = 6
	}
	return Node{Kind: KindGrid, Cols: cols, Gap: gap, Children: children}
}

func Col(span, xlSpan int, children ...Node) Node {
	return Node{Kind: KindCol, Span: span, XlSpan: xlSpan, Children: children}
}

func Stack(direction string, gap int, children ...Node) Node {
	if direction == "" {
		direction = "col"
	}
	return Node{Kind: KindStack, Direction: direction, Gap: gap, Children: children}
}

func Card(title i18n.Text, body ...Node) Node {
	return Node{Kind: KindCard, Title: title, Body: body}
}

func StatMetric(label i18n.Text, value, icon, trend, trendDir string, hint i18n.Text) Node {
	return Node{
		Kind:     KindStatMetric,
		Label:    label,
		Value:    value,
		Icon:     icon,
		Trend:    trend,
		TrendDir: trendDir,
		Hint:     hint,
	}
}

func Badge(text i18n.Text, tone, style string) Node {
	if tone == "" {
		tone = "brand"
	}
	if style == "" {
		style = "light"
	}
	return Node{Kind: KindBadge, Label: text, Tone: tone, Style: style}
}

func Alert(tone string, title, message i18n.Text) Node {
	if tone == "" {
		tone = "info"
	}
	return Node{Kind: KindAlert, Tone: tone, Title: title, Message: message}
}

func Progress(label i18n.Text, currentText string, percent int, tone string) Node {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	if tone == "" {
		tone = "brand"
	}
	return Node{
		Kind:        KindProgress,
		Label:       label,
		CurrentText: currentText,
		Percent:     percent,
		Tone:        tone,
	}
}

func Button(label i18n.Text, variant, size string) Node {
	if variant == "" {
		variant = "primary"
	}
	if size == "" {
		size = "md"
	}
	return Node{Kind: KindButton, Label: label, Variant: variant, Size: size}
}

func ActionButton(label i18n.Text, variant string, action ActionRef) Node {
	b := Button(label, variant, "md")
	b.Action = &action
	return b
}

func HTMLFragment(html string) Node {
	return Node{Kind: KindHTMLFragment, HTML: html}
}

func SandboxIsland(title i18n.Text, srcDoc, height string) Node {
	if height == "" {
		height = "220px"
	}
	return Node{Kind: KindSandboxIsland, Title: title, SrcDoc: srcDoc, Height: height}
}

func CodeBlock(language string, title i18n.Text, code string) Node {
	return Node{Kind: KindCodeBlock, Language: language, Title: title, Code: code}
}

func Link(label i18n.Text, href, tone string, external bool) Node {
	return Node{Kind: KindLink, Label: label, Href: href, Tone: tone, External: external}
}

func Notification(tone string, title, message i18n.Text, dismissible bool) Node {
	if tone == "" {
		tone = "info"
	}
	return Node{Kind: KindNotification, Tone: tone, Title: title, Message: message, Dismissible: dismissible}
}

func Spinner(label i18n.Text, size, tone string) Node {
	return Node{Kind: KindSpinner, Label: label, Size: size, Tone: tone}
}

func LineChart(title i18n.Text, categories []string, series []ChartSeries, area bool) Node {
	return Node{Kind: KindLineChart, Title: title, Categories: categories, Series: series, Area: area}
}

func BarChart(title i18n.Text, categories []string, series []ChartSeries, horizontal, stacked bool) Node {
	return Node{Kind: KindBarChart, Title: title, Categories: categories, Series: series, Horizontal: horizontal, Stacked: stacked}
}

func PieChart(title i18n.Text, slices []PieSlice, donut bool, centerLabel, centerValue string) Node {
	return Node{Kind: KindPieChart, Title: title, Slices: slices, Donut: donut, CenterLabel: centerLabel, CenterValue: centerValue}
}

func RadialChart(title, label i18n.Text, percent int, tone, hint string) Node {
	return Node{Kind: KindRadialChart, Title: title, Label: label, Percent: percent, Tone: tone, CurrentText: hint}
}

func RadarChart(title i18n.Text, axes []string, series []ChartSeries) Node {
	return Node{Kind: KindRadarChart, Title: title, Axes: axes, Series: series}
}

// ParseUnifiedDiff converts a standard unified diff string into structured DiffHunks
// and line counts for TailAdmin's KindDiffViewer.
func ParseUnifiedDiff(diff string) (hunks []DiffHunk, adds, dels int) {
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	var cur *DiffHunk
	oldLine, newLine := 1, 1

	for _, line := range lines {
		if strings.HasPrefix(line, "@@") {
			if cur != nil {
				hunks = append(hunks, *cur)
			}
			cur = &DiffHunk{Header: line}
			// Parse @@ -old,count +new,count @@ best-effort.
			fields := strings.Fields(line)
			for _, f := range fields {
				if strings.HasPrefix(f, "-") {
					numStr := strings.SplitN(strings.TrimPrefix(f, "-"), ",", 2)[0]
					if n, err := strconv.Atoi(numStr); err == nil {
						oldLine = n
					}
				} else if strings.HasPrefix(f, "+") {
					numStr := strings.SplitN(strings.TrimPrefix(f, "+"), ",", 2)[0]
					if n, err := strconv.Atoi(numStr); err == nil {
						newLine = n
					}
				}
			}
			continue
		}
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
			continue
		}
		if cur == nil {
			if strings.TrimSpace(line) == "" {
				continue
			}
			cur = &DiffHunk{Header: "@@"}
		}
		switch {
		case strings.HasPrefix(line, "+"):
			cur.Lines = append(cur.Lines, DiffLine{Kind: "add", NewNum: newLine, Text: line[1:]})
			newLine++
			adds++
		case strings.HasPrefix(line, "-"):
			cur.Lines = append(cur.Lines, DiffLine{Kind: "del", OldNum: oldLine, Text: line[1:]})
			oldLine++
			dels++
		default:
			text := line
			if strings.HasPrefix(line, " ") {
				text = line[1:]
			}
			cur.Lines = append(cur.Lines, DiffLine{Kind: "ctx", OldNum: oldLine, NewNum: newLine, Text: text})
			oldLine++
			newLine++
		}
	}
	if cur != nil {
		hunks = append(hunks, *cur)
	}
	return hunks, adds, dels
}
