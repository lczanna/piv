package mdx

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// A detail request must identify one cell. Reject unsupported sets,
// calculated members and subselects instead of losing any of their filters.
type Drillthrough struct {
	Cube    string
	MaxRows int
	Members []MemberRef
}

var drillStart = regexp.MustCompile(`(?i)^DRILLTHROUGH\b`)
var drillToken = regexp.MustCompile(`^([A-Za-z]+|[0-9]+|[(){},.;&]|\[(?:[^\]]|\]\])*\])`)
var errDrill = errors.New("Show Details needs one cell with simple filters. Select a single item in each filter and try again")

func IsDrillthrough(s string) bool { return drillStart.MatchString(strings.TrimSpace(s)) }

type detailTokens []string

func (p *detailTokens) take(expected string) bool {
	if len(*p) == 0 || !strings.EqualFold((*p)[0], expected) {
		return false
	}
	*p = (*p)[1:]
	return true
}
func (p *detailTokens) name() (string, bool) {
	if len(*p) == 0 || (*p)[0][0] != '[' {
		return "", false
	}
	s := (*p)[0]
	*p = (*p)[1:]
	return strings.ReplaceAll(s[1:len(s)-1], "]]", "]"), true
}

func (p *detailTokens) member() (MemberRef, bool) {
	var ref MemberRef
	dimension, ok := p.name()
	if !ok || !p.take(".") {
		return ref, false
	}
	hierarchy, ok := p.name()
	if !ok {
		return ref, false
	}
	ref.Dimension, ref.Hierarchy = dimension, hierarchy
	if ref.IsMeasures() {
		return ref, true
	}
	if !p.take(".") {
		return ref, false
	}
	if !p.take("&") {
		level, ok := p.name()
		if !ok {
			return ref, false
		}
		if level == "All" {
			return ref, true
		}
		ref.Level = level
		if !p.take(".") || !p.take("&") {
			return ref, false
		}
	}
	ref.Member, ref.HasMemberKey = p.name()
	return ref, ref.HasMemberKey
}

func (p *detailTokens) cell(d *Drillthrough) bool {
	set := p.take("{")
	tuple := p.take("(")
	for {
		member, ok := p.member()
		if !ok {
			return false
		}
		d.Members = append(d.Members, member)
		if !tuple || !p.take(",") {
			break
		}
	}
	return (!tuple || p.take(")")) && (!set || p.take("}"))
}

func ParseDrillthrough(statement string) (Drillthrough, error) {
	var d Drillthrough
	var p detailTokens
	for s := strings.TrimSpace(statement); s != ""; {
		token := drillToken.FindString(s)
		if token == "" || len(p) > 4096 {
			return d, errDrill
		}
		p = append(p, token)
		s = strings.TrimSpace(s[len(token):])
	}
	if !p.take("DRILLTHROUGH") {
		return d, errDrill
	}
	if p.take("MAXROWS") {
		if len(p) == 0 {
			return d, errDrill
		}
		n, err := strconv.Atoi(p[0])
		if err != nil || n < 1 {
			return d, errDrill
		}
		p = p[1:]
		d.MaxRows = n
	}
	if !p.take("SELECT") {
		return d, errDrill
	}
	if !p.take("FROM") {
		for {
			if !p.cell(&d) || !p.take("ON") || !(p.take("0") || p.take("1") || p.take("COLUMNS") || p.take("ROWS")) {
				return d, errDrill
			}
			if !p.take(",") {
				break
			}
		}
		if !p.take("FROM") {
			return d, errDrill
		}
	}
	var ok bool
	d.Cube, ok = p.name()
	if !ok {
		return d, errDrill
	}
	if p.take("WHERE") && !p.cell(&d) {
		return d, errDrill
	}
	p.take(";")
	if len(p) != 0 || len(d.Members) == 0 {
		return d, errDrill
	}
	return d, nil
}
