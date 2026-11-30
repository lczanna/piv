package mdx

import (
	"regexp"
	"strings"
)

var (
	cellPropertiesSuffixRE = regexp.MustCompile(`(?i)\s+CELL\s+PROPERTIES\s+.*$`)
	selectKeywordRE        = regexp.MustCompile(`(?i)\bSELECT\b`)
	fromCubeRE             = regexp.MustCompile(`(?i)FROM\s+\[([^\]]+)\]`)
	whereClauseRE          = regexp.MustCompile(`(?i)WHERE\s+\((.+?)\)\s*$`)
	selectPrefixRE         = regexp.MustCompile(`(?i)^SELECT\s+`)
	fromSubselectRE        = regexp.MustCompile(`(?i)\bFROM\s*\(`)
	subselectColumnsRE     = regexp.MustCompile(`(?i)^\s*SELECT\s+(.+?)\s+ON\s+COLUMNS\b`)
	withMeasureRE          = regexp.MustCompile(`(?i)MEASURE\s+'[^']+'\[([^\]]+)\]\s*=\s*([A-Z]+)\s*\(\s*'[^']+'\[([^\]]+)\]\s*\)`)

	dimensionPropertiesSuffixRE = regexp.MustCompile(`(?i)\s+DIMENSION\s+PROPERTIES\s+[\w\s,]+$`)
	dimensionPropertiesRE       = regexp.MustCompile(`(?is)DIMENSION\s+PROPERTIES\s+(.+?)\s+ON\s+(COLUMNS|ROWS)`)
	cellPropertiesRE            = regexp.MustCompile(`(?i)CELL\s+PROPERTIES\s+(.+)$`)

	drilldownExclusionRE = regexp.MustCompile(`^\{\s*-\s*\{(.+)\}\s*\}$`)
	bracketPartsRE       = regexp.MustCompile(`\[([^\]]*)\]`)
	memberKeyRE          = regexp.MustCompile(`&\[([^\]]*)\]`)
)

var defaultCellProperties = []string{"VALUE", "FORMATTED_VALUE", "FORMAT_STRING"}

// CollapseMdxWhitespace collapses whitespace outside bracketed/quoted literals.
func CollapseMdxWhitespace(text string) string {
	if text == "" {
		return ""
	}

	var out strings.Builder
	pendingSpace := false
	bracketDepth := 0
	inQuote := false

	for i := 0; i < len(text); i++ {
		ch := text[i]

		if inQuote {
			out.WriteByte(ch)
			if ch == '\'' && i+1 < len(text) && text[i+1] == '\'' {
				out.WriteByte(text[i+1])
				i++
				continue
			}
			if ch == '\'' {
				inQuote = false
			}
			continue
		}

		if ch == '\'' {
			if pendingSpace {
				maybeWriteSpace(&out)
				pendingSpace = false
			}
			out.WriteByte(ch)
			inQuote = true
			continue
		}

		if ch == '[' {
			if pendingSpace {
				maybeWriteSpace(&out)
				pendingSpace = false
			}
			bracketDepth++
			out.WriteByte(ch)
			continue
		}

		if ch == ']' {
			if bracketDepth > 0 {
				bracketDepth--
			}
			if pendingSpace {
				maybeWriteSpace(&out)
				pendingSpace = false
			}
			out.WriteByte(ch)
			continue
		}

		if isWhitespaceByte(ch) && bracketDepth == 0 {
			pendingSpace = true
			continue
		}

		if pendingSpace {
			maybeWriteSpace(&out)
			pendingSpace = false
		}
		out.WriteByte(ch)
	}

	return strings.TrimSpace(out.String())
}

func maybeWriteSpace(out *strings.Builder) {
	if out.Len() == 0 {
		return
	}
	s := out.String()
	if s[len(s)-1] != ' ' {
		out.WriteByte(' ')
	}
}

func isWhitespaceByte(ch byte) bool {
	switch ch {
	case ' ', '\n', '\r', '\t', '\v', '\f':
		return true
	default:
		return false
	}
}

// Parser parses the supported MDX subset emitted by Excel/Power BI clients.
type Parser struct{}

// Parse parses MDX into MdxQuery.
func (p *Parser) Parse(mdx string) (*MdxQuery, error) {
	mdxClean := CollapseMdxWhitespace(strings.TrimSpace(mdx))
	q := &MdxQuery{
		RawStatement:          strings.TrimSpace(mdx),
		Slicer:                []MemberRef{},
		WithMeasures:          map[string]CalcMeasure{},
		DimensionProperties:   []string{},
		DimensionPropertyAxes: map[string]struct{}{},
		CellProperties:        append([]string{}, defaultCellProperties...),
	}

	q.DimensionProperties, q.DimensionPropertyAxes = extractDimensionProperties(mdxClean)
	q.CellProperties = extractCellProperties(mdxClean)

	// Remove trailing CELL PROPERTIES so WHERE slicer parsing remains simple.
	mdxClean = cellPropertiesSuffixRE.ReplaceAllString(mdxClean, "")

	if strings.HasPrefix(strings.ToUpper(mdxClean), "WITH ") {
		if idx := selectKeywordRE.FindStringIndex(mdxClean); idx != nil {
			withClause := strings.TrimSpace(mdxClean[:idx[0]])
			q.WithMeasures = p.parseWithMeasures(withClause)
			mdxClean = strings.TrimSpace(mdxClean[idx[0]:])
		}
	}

	subselectSlicer := p.parseSubselectSlicer(mdxClean)
	q.Slicer = append(q.Slicer, subselectSlicer...)
	slicerSeen := make(map[string]struct{}, len(q.Slicer))
	for _, ref := range q.Slicer {
		slicerSeen[slicerKey(ref)] = struct{}{}
	}

	fromMatch := fromCubeRE.FindStringSubmatchIndex(mdxClean)
	if fromMatch != nil && len(fromMatch) >= 4 {
		q.Cube = mdxClean[fromMatch[2]:fromMatch[3]]
	}

	whereMatch := whereClauseRE.FindStringSubmatchIndex(mdxClean)
	if whereMatch != nil && len(whereMatch) >= 4 {
		whereExpr := mdxClean[whereMatch[2]:whereMatch[3]]
		for _, ref := range p.parseSlicer(whereExpr) {
			appendUniqueSlicer(&q.Slicer, ref, slicerSeen)
		}
		mdxClean = strings.TrimSpace(mdxClean[:whereMatch[0]])
	}

	if fromMatch != nil {
		mdxClean = strings.TrimSpace(mdxClean[:fromMatch[0]])
	}

	mdxClean = strings.TrimSpace(selectPrefixRE.ReplaceAllString(mdxClean, ""))
	axes := p.splitAxes(mdxClean)

	if expr, ok := axes["COLUMNS"]; ok {
		q.RawColumnsExpr = expr
		q.Columns = p.parseAxis(expr, "COLUMNS")
	}
	if expr, ok := axes["ROWS"]; ok {
		q.RawRowsExpr = expr
		q.Rows = p.parseAxis(expr, "ROWS")
	}
	return q, nil
}

func slicerKey(ref MemberRef) string {
	return ref.Dimension + "\x1f" + ref.Hierarchy + "\x1f" + ref.Level + "\x1f" + ref.Member
}

func appendUniqueSlicer(target *[]MemberRef, ref MemberRef, seen map[string]struct{}) {
	key := slicerKey(ref)
	if _, ok := seen[key]; ok {
		return
	}
	seen[key] = struct{}{}
	*target = append(*target, ref)
}

func extractDimensionProperties(mdxText string) ([]string, map[string]struct{}) {
	if mdxText == "" {
		return []string{}, map[string]struct{}{}
	}

	axes := map[string]struct{}{}
	seen := map[string]struct{}{}
	out := []string{}
	matches := dimensionPropertiesRE.FindAllStringSubmatch(mdxText, -1)
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		rawProps := m[1]
		axisKeyword := strings.ToUpper(m[2])
		axisName := "Axis1"
		if axisKeyword == "COLUMNS" {
			axisName = "Axis0"
		}
		axes[axisName] = struct{}{}

		parts := strings.Split(rawProps, ",")
		for _, part := range parts {
			name := strings.ToUpper(strings.TrimSpace(part))
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	return out, axes
}

func extractCellProperties(mdxText string) []string {
	if mdxText == "" {
		return append([]string{}, defaultCellProperties...)
	}
	m := cellPropertiesRE.FindStringSubmatch(mdxText)
	if len(m) < 2 {
		return append([]string{}, defaultCellProperties...)
	}

	out := []string{}
	for _, part := range strings.Split(m[1], ",") {
		name := strings.ToUpper(strings.TrimSpace(part))
		if name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return append([]string{}, defaultCellProperties...)
	}
	return out
}

func (p *Parser) parseSubselectSlicer(mdxText string) []MemberRef {
	m := fromSubselectRE.FindStringIndex(mdxText)
	if m == nil {
		return nil
	}

	start := strings.Index(mdxText[m[0]:], "(")
	if start < 0 {
		return nil
	}
	start += m[0]

	depth := 0
	end := -1
	for i := start; i < len(mdxText); i++ {
		switch mdxText[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = i
				break
			}
		}
		if end >= 0 {
			break
		}
	}
	if end <= start {
		return nil
	}

	inner := strings.TrimSpace(mdxText[start+1 : end])
	if !strings.HasPrefix(strings.ToUpper(inner), "SELECT ") {
		return nil
	}
	sm := subselectColumnsRE.FindStringSubmatch(inner)
	if len(sm) < 2 {
		return nil
	}
	expr := strings.TrimSpace(sm[1])
	if strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") {
		expr = strings.TrimSpace(expr[1 : len(expr)-1])
	}

	refs := []MemberRef{}
	seen := map[string]struct{}{}

	var appendRef func(token string)
	appendRef = func(token string) {
		token = strings.TrimSpace(token)
		if token == "" {
			return
		}

		if strings.HasPrefix(token, "(") && strings.HasSuffix(token, ")") {
			for _, nested := range p.splitTopLevelCommas(strings.TrimSpace(token[1 : len(token)-1])) {
				appendRef(nested)
			}
			return
		}

		if !strings.HasPrefix(token, "[") {
			return
		}

		ref := p.parseMemberRef(token)
		if ref.IsMeasures() || ref.Member == "" {
			return
		}

		key := slicerKey(ref)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, ref)
	}

	for _, part := range p.splitTopLevelCommas(expr) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			for _, item := range p.splitTopLevelCommas(strings.TrimSpace(part[1 : len(part)-1])) {
				appendRef(item)
			}
			continue
		}
		appendRef(part)
	}

	return refs
}

func (p *Parser) parseWithMeasures(withClause string) map[string]CalcMeasure {
	out := map[string]CalcMeasure{}
	if withClause == "" {
		return out
	}

	matches := withMeasureRE.FindAllStringSubmatch(withClause, -1)
	for _, m := range matches {
		if len(m) < 4 {
			continue
		}
		name := strings.TrimSpace(m[1])
		agg := strings.ToLower(strings.TrimSpace(m[2]))
		col := strings.TrimSpace(m[3])
		if name == "" || agg == "" || col == "" {
			continue
		}
		if agg == "average" {
			agg = "avg"
		}
		out[name] = CalcMeasure{Agg: agg, Column: col}
	}
	return out
}

func (p *Parser) splitAxes(body string) map[string]string {
	axes := map[string]string{}

	normalizeAxis := func(token string) string {
		switch strings.ToUpper(token) {
		case "COLUMNS", "0":
			return "COLUMNS"
		case "ROWS", "1":
			return "ROWS"
		default:
			return ""
		}
	}

	findNextAxis := func(startIdx int) (int, int, string, bool) {
		dp, db, ds := 0, 0, 0
		for i := startIdx; i < len(body); i++ {
			switch body[i] {
			case '(':
				dp++
			case ')':
				dp--
			case '{':
				db++
			case '}':
				db--
			case '[':
				ds++
			case ']':
				ds--
			}

			if dp != 0 || db != 0 || ds != 0 {
				continue
			}

			if i+2 > len(body) || !strings.EqualFold(body[i:i+2], "ON") {
				continue
			}
			prevOK := i == 0 || isWhitespaceByte(body[i-1])
			if !prevOK {
				continue
			}

			j := i + 2
			if j >= len(body) || !isWhitespaceByte(body[j]) {
				continue
			}
			for j < len(body) && isWhitespaceByte(body[j]) {
				j++
			}
			k := j
			for k < len(body) && isWordByte(body[k]) {
				k++
			}
			axis := normalizeAxis(body[j:k])
			if axis == "" {
				continue
			}
			nextOK := k == len(body) || !isWordByte(body[k])
			if !nextOK {
				continue
			}
			return i, k, axis, true
		}
		return 0, 0, "", false
	}

	cursor := 0
	for {
		onStart, onEnd, axisName, ok := findNextAxis(cursor)
		if !ok {
			break
		}

		expr := strings.TrimSpace(body[cursor:onStart])
		if expr != "" {
			axes[axisName] = expr
		}

		cursor = onEnd
		for cursor < len(body) && isWhitespaceByte(body[cursor]) {
			cursor++
		}
		if cursor < len(body) && body[cursor] == ',' {
			cursor++
		}
		for cursor < len(body) && isWhitespaceByte(body[cursor]) {
			cursor++
		}
	}
	return axes
}

func isWordByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
}

func (p *Parser) parseAxis(expr string, axisName string) *AxisExpression {
	nonEmpty := strings.HasPrefix(strings.ToUpper(expr), "NON EMPTY")
	if nonEmpty && len(expr) >= 9 {
		expr = strings.TrimSpace(expr[9:])
	}

	expr = strings.TrimSpace(dimensionPropertiesSuffixRE.ReplaceAllString(expr, ""))
	return &AxisExpression{
		Axis:       axisName,
		Expression: p.parseSetExpression(expr),
		NonEmpty:   nonEmpty,
	}
}

func (p *Parser) parseSetExpression(expr string) any {
	expr = strings.TrimSpace(expr)
	upper := strings.ToUpper(expr)

	if strings.HasPrefix(upper, "ADDCALCULATEDMEMBERS") {
		return p.parseSetExpression(p.extractParens(expr, "ADDCALCULATEDMEMBERS"))
	}

	if strings.HasPrefix(upper, "HIERARCHIZE") {
		return Hierarchize{InnerSet: p.parseSetExpression(p.extractParens(expr, "HIERARCHIZE"))}
	}

	if strings.HasPrefix(upper, "CROSSJOIN") {
		parts := p.splitTopLevelCommas(p.extractParens(expr, "CROSSJOIN"))
		sets := make([]any, 0, len(parts))
		for _, part := range parts {
			sets = append(sets, p.parseSetExpression(part))
		}
		return CrossJoin{Sets: sets}
	}

	if strings.HasPrefix(upper, "DRILLDOWNMEMBER") {
		parts := p.splitTopLevelCommas(p.extractParens(expr, "DRILLDOWNMEMBER"))
		if len(parts) == 0 {
			return expr
		}
		baseSet := p.parseSetExpression(parts[0])

		var expandMember *MemberRef
		var expandSet any
		var targetHierarchy *MemberRef
		excludeMembers := []MemberRef{}

		if len(parts) >= 2 {
			arg2 := strings.TrimSpace(parts[1])
			if m := drilldownExclusionRE.FindStringSubmatch(arg2); len(m) >= 2 {
				inner := m[1]
				setItems := []any{}
				for _, token := range p.splitTopLevelCommas(inner) {
					token = strings.TrimSpace(token)
					if token == "" {
						continue
					}
					ref := p.parseMemberRef(token)
					excludeMembers = append(excludeMembers, ref)
					setItems = append(setItems, ref)
				}
				expandSet = SetExpression{Items: setItems}
			} else if (strings.HasPrefix(arg2, "{") && strings.HasSuffix(arg2, "}")) ||
				strings.HasPrefix(strings.ToUpper(arg2), "CROSSJOIN(") {
				expandSet = p.parseSetExpression(arg2)
			} else {
				ref := p.parseMemberRef(trimBraces(arg2))
				expandMember = &ref
			}
		}

		if len(parts) >= 3 {
			arg3 := strings.TrimSpace(parts[2])
			if arg3 != "" {
				ref := p.parseMemberRef(trimBraces(arg3))
				targetHierarchy = &ref
			}
		}

		return DrillDownMember{
			BaseSet:         baseSet,
			ExpandMember:    expandMember,
			ExpandSet:       expandSet,
			TargetHierarchy: targetHierarchy,
			ExcludeMembers:  excludeMembers,
		}
	}

	if strings.HasPrefix(upper, "DRILLDOWNLEVEL") {
		parts := p.splitTopLevelCommas(p.extractParens(expr, "DRILLDOWNLEVEL"))
		if len(parts) > 0 {
			return DrillDownLevel{BaseSet: p.parseSetExpression(parts[0])}
		}
	}

	if strings.HasPrefix(expr, "{") && strings.HasSuffix(expr, "}") {
		rawItems := p.splitTopLevelCommas(strings.TrimSpace(expr[1 : len(expr)-1]))
		parsed := make([]any, 0, len(rawItems))
		for _, item := range rawItems {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}

			if strings.HasPrefix(item, "(") && strings.HasSuffix(item, ")") {
				tupleMembers := p.splitTopLevelCommas(strings.TrimSpace(item[1 : len(item)-1]))
				for _, tm := range tupleMembers {
					parsed = append(parsed, p.parseMemberRef(strings.TrimSpace(tm)))
				}
				continue
			}

			itemUpper := strings.ToUpper(item)
			if strings.HasPrefix(itemUpper, "ADDCALCULATEDMEMBERS(") ||
				strings.HasPrefix(itemUpper, "HIERARCHIZE(") ||
				strings.HasPrefix(itemUpper, "CROSSJOIN(") ||
				strings.HasPrefix(itemUpper, "DRILLDOWNMEMBER(") ||
				strings.HasPrefix(itemUpper, "DRILLDOWNLEVEL(") {
				parsed = append(parsed, p.parseSetExpression(item))
				continue
			}

			if strings.HasSuffix(itemUpper, ".ALLMEMBERS") {
				parsed = append(parsed, MembersFunction{MemberRef: p.parseMemberRef(item[:len(item)-11])})
				continue
			}
			if strings.HasSuffix(itemUpper, ".MEMBERS") {
				parsed = append(parsed, MembersFunction{MemberRef: p.parseMemberRef(item[:len(item)-8])})
				continue
			}
			if strings.HasSuffix(itemUpper, ".CHILDREN") {
				parsed = append(parsed, ChildrenFunction{MemberRef: p.parseMemberRef(item[:len(item)-9])})
				continue
			}
			if strings.HasPrefix(itemUpper, "[MEASURES]") {
				parsed = append(parsed, MeasureRef{Name: extractMeasureName(item)})
				continue
			}
			parsed = append(parsed, p.parseMemberRef(item))
		}
		return SetExpression{Items: parsed}
	}

	if strings.HasPrefix(expr, "[") {
		if strings.HasSuffix(upper, ".ALLMEMBERS") {
			return MembersFunction{MemberRef: p.parseMemberRef(expr[:len(expr)-11])}
		}
		if strings.HasSuffix(upper, ".MEMBERS") {
			return MembersFunction{MemberRef: p.parseMemberRef(expr[:len(expr)-8])}
		}
		if strings.HasSuffix(upper, ".CHILDREN") {
			return ChildrenFunction{MemberRef: p.parseMemberRef(expr[:len(expr)-9])}
		}
		return p.parseMemberRef(expr)
	}

	return expr
}

func trimBraces(text string) string {
	return strings.Trim(text, "{}")
}

func (p *Parser) parseMemberRef(expr string) MemberRef {
	expr = strings.TrimSpace(expr)
	partsMatch := bracketPartsRE.FindAllStringSubmatch(expr, -1)
	parts := make([]string, 0, len(partsMatch))
	for _, m := range partsMatch {
		if len(m) > 1 {
			parts = append(parts, m[1])
		}
	}

	ref := MemberRef{}
	if len(parts) > 0 {
		ref.Dimension = parts[0]
	}

	if m := memberKeyRE.FindStringSubmatch(expr); len(m) >= 2 {
		ref.Member = m[1]
		ref.HasMemberKey = true
		if len(parts) > 3 {
			ref.Level = parts[2]
		}
	} else if len(parts) > 2 {
		ref.Level = parts[2]
	}

	if len(parts) > 1 {
		ref.Hierarchy = parts[1]
	}
	return ref
}

func (p *Parser) parseSlicer(text string) []MemberRef {
	items := p.splitTopLevelCommas(text)
	out := make([]MemberRef, 0, len(items))
	for _, item := range items {
		out = append(out, p.parseMemberRef(strings.TrimSpace(item)))
	}
	return out
}

func (p *Parser) extractParens(expr string, funcName string) string {
	upperExpr := strings.ToUpper(expr)
	upperFunc := strings.ToUpper(funcName)
	start := strings.Index(upperExpr, upperFunc)
	if start < 0 {
		return ""
	}
	start += len(funcName)
	for start < len(expr) && expr[start] != '(' {
		start++
	}
	if start >= len(expr) || expr[start] != '(' {
		return ""
	}

	depth := 0
	for i := start; i < len(expr); i++ {
		switch expr[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return expr[start+1 : i]
			}
		}
	}
	return ""
}

func (p *Parser) splitTopLevelCommas(expr string) []string {
	parts := []string{}
	depthParen := 0
	depthBrace := 0
	start := 0

	for i := 0; i < len(expr); i++ {
		switch expr[i] {
		case '(':
			depthParen++
		case ')':
			depthParen--
		case '{':
			depthBrace++
		case '}':
			depthBrace--
		case ',':
			if depthParen == 0 && depthBrace == 0 {
				parts = append(parts, expr[start:i])
				start = i + 1
			}
		}
	}

	if start <= len(expr) {
		tail := expr[start:]
		if tail != "" {
			parts = append(parts, tail)
		}
	}
	return parts
}

func extractBracketName(expr string, index int) string {
	matches := bracketPartsRE.FindAllStringSubmatch(expr, -1)
	if index < 0 || index >= len(matches) {
		return ""
	}
	if len(matches[index]) < 2 {
		return ""
	}
	return matches[index][1]
}

func extractMeasureName(expr string) string {
	name := strings.TrimSpace(extractBracketName(expr, 1))
	if name != "" {
		return name
	}
	text := strings.TrimSpace(expr)
	upper := strings.ToUpper(text)
	prefix := "[MEASURES]."
	if strings.HasPrefix(upper, prefix) {
		tail := strings.TrimSpace(text[len(prefix):])
		tail = strings.TrimPrefix(tail, "[")
		tail = strings.TrimSuffix(tail, "]")
		return strings.TrimSpace(tail)
	}
	return ""
}
