package mdx

// CalcMeasure stores one WITH MEASURE definition.
type CalcMeasure struct {
	Agg    string
	Column string
}

// MemberRef is a parsed [Dim].[Hierarchy].[Level].&[Member] reference.
type MemberRef struct {
	Dimension    string
	Hierarchy    string
	Level        string
	Member       string
	HasMemberKey bool
}

// IsMeasures reports whether this ref targets the Measures dimension.
func (m MemberRef) IsMeasures() bool {
	return m.Dimension == "Measures"
}

// MembersFunction represents .Members or .AllMembers.
type MembersFunction struct {
	MemberRef MemberRef
}

// ChildrenFunction represents .Children.
type ChildrenFunction struct {
	MemberRef MemberRef
}

// MeasureRef is an explicit [Measures].[X] projection.
type MeasureRef struct {
	Name string
}

// CrossJoin represents CROSSJOIN(set1, set2, ...).
type CrossJoin struct {
	Sets []any
}

// DrillDownMember represents DRILLDOWNMEMBER(base, ...).
type DrillDownMember struct {
	BaseSet         any
	ExpandMember    *MemberRef
	ExpandSet       any
	TargetHierarchy *MemberRef
	ExcludeMembers  []MemberRef
}

// DrillDownLevel represents DRILLDOWNLEVEL(base).
type DrillDownLevel struct {
	BaseSet any
}

// Hierarchize represents HIERARCHIZE(expr).
type Hierarchize struct {
	InnerSet any
}

// SetExpression is a generic MDX set container.
type SetExpression struct {
	Items []any
}

// AxisExpression stores one axis clause (rows/columns).
type AxisExpression struct {
	Axis       string
	Expression any
	NonEmpty   bool
}

// MdxQuery is the parsed query AST.
type MdxQuery struct {
	Columns      *AxisExpression
	Rows         *AxisExpression
	Cube         string
	RawStatement string

	Slicer []MemberRef

	WithMeasures map[string]CalcMeasure

	RawColumnsExpr string
	RawRowsExpr    string

	DimensionProperties   []string
	DimensionPropertyAxes map[string]struct{}
	CellProperties        []string
}
