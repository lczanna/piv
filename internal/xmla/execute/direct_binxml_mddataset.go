package execute

import (
	"encoding/xml"
	"io"
	"math"
	"strconv"
	"strings"

	"piv/internal/model"
	"piv/internal/xmla/soap"
)

func (d *directOneAxisMDDataSet) writeCompiledBinaryEnvelopeTo(w io.Writer) error {
	return writeCompiledMDDataSetEnvelopeTo(
		w,
		d.sessionID,
		d.cube,
		filteredBinaryDimensionProps(d.dimensionProps),
		d.dimensionPropAxes,
		d.cellProps,
		d.layoutForMetadata(),
		false,
		d.renderOptions,
		func(bw *soap.DirectBinXMLWriter, dimensionProps []string) error {
			if err := d.directEmitAxes(bw, dimensionProps); err != nil {
				return err
			}
			return d.directEmitCellData(bw)
		},
	)
}

func writeCompiledMDDataSetEnvelopeTo(
	w io.Writer,
	sessionID string,
	cube *model.CubeConfig,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	cellProps map[string]struct{},
	layout axisRenderLayout,
	suppressCells bool,
	renderOpts renderOptions,
	writeBody func(*soap.DirectBinXMLWriter, []string) error,
) error {
	bw := soap.NewDirectBinXMLResponseWriter(w)
	if err := predefineMDDataSetQNames(bw); err != nil {
		return err
	}
	if err := directStartElement(bw, soap.SOAPNS, "Envelope", binarySOAPEnvelopeAttrs()...); err != nil {
		return err
	}
	if err := directBinaryExecuteSessionHeader(bw, sessionID); err != nil {
		return err
	}
	if err := directStartElement(bw, soap.SOAPNS, "Body"); err != nil {
		return err
	}
	if err := directStartElement(bw, soap.XMLANS, "ExecuteResponse", xmlNSAttr("", soap.XMLANS)); err != nil {
		return err
	}
	if err := directStartElement(bw, soap.XMLANS, "return"); err != nil {
		return err
	}
	if err := directStartElement(bw, soap.MDDataSetNS, "root", mdDataSetRootNamespaceAttrs()...); err != nil {
		return err
	}
	dimensionProps = filteredBinaryDimensionProps(dimensionProps)
	if err := directEmitOlapInfo(bw, cube, dimensionProps, dimensionPropAxes, cellProps, layout); err != nil {
		return err
	}
	if err := maybeRebaseMDDataSetBodyQNames(bw); err != nil {
		return err
	}
	if writeBody == nil {
		writeBody = func(w *soap.DirectBinXMLWriter, dimensionProps []string) error {
			if err := directEmitLayoutAxes(w, layout, dimensionProps, renderOpts); err != nil {
				return err
			}
			return directEmitLayoutCellData(w, layout, cellProps, suppressCells, renderOpts)
		}
	}
	if err := writeBody(bw, dimensionProps); err != nil {
		return err
	}
	if err := directEndElement(bw, soap.MDDataSetNS, "root"); err != nil {
		return err
	}
	if err := directEndElement(bw, soap.XMLANS, "return"); err != nil {
		return err
	}
	if err := directEndElement(bw, soap.XMLANS, "ExecuteResponse"); err != nil {
		return err
	}
	if err := directEndElement(bw, soap.SOAPNS, "Body"); err != nil {
		return err
	}
	if err := directEndElement(bw, soap.SOAPNS, "Envelope"); err != nil {
		return err
	}
	return bw.Flush()
}

func predefineMDDataSetQNames(w *soap.DirectBinXMLWriter) error {
	for _, qname := range append(mdDataSetHotBodyQNames(), mdDataSetEnvelopeQNames()...) {
		if err := w.PredefineQName(qname.ns, qname.prefix, qname.local); err != nil {
			return err
		}
	}
	return nil
}

type directQNamePlan struct {
	ns     string
	prefix string
	local  string
}

func mdDataSetHotBodyQNames() []directQNamePlan {
	return []directQNamePlan{
		{soap.MDDataSetNS, "", "Member"},
		{soap.MDDataSetNS, "", "UName"},
		{soap.MDDataSetNS, "", "Caption"},
		{soap.MDDataSetNS, "", "LName"},
		{soap.MDDataSetNS, "", "LNum"},
		{soap.MDDataSetNS, "", "DisplayInfo"},
		{soap.MDDataSetNS, "", "Cell"},
		{soap.MDDataSetNS, "", "Value"},
		{soap.MDDataSetNS, "", "FmtValue"},
		{soap.MDDataSetNS, "", "Tuple"},
		{soap.MDDataSetNS, "", "Tuples"},
		{soap.MDDataSetNS, "", "Axis"},
		{soap.MDDataSetNS, "", "Axes"},
		{soap.MDDataSetNS, "", "CellData"},
		{"", "", "CellOrdinal"},
		{"", "", "name"},
		{"", "", "Size"},
		{"", "", "Hierarchy"},
		{"", "", "type"},
		{soap.MDDataSetNS, "", "PARENT_UNIQUE_NAME"},
		{soap.MDDataSetNS, "", "HIERARCHY_UNIQUE_NAME"},
		{soap.MDDataSetNS, "", "MEMBER_UNIQUE_NAME"},
		{soap.MDDataSetNS, "", "MEMBER_CAPTION"},
		{soap.MDDataSetNS, "", "MEMBER_TYPE"},
	}
}

func mdDataSetEnvelopeQNames() []directQNamePlan {
	return []directQNamePlan{
		{soap.SOAPNS, "SOAP-ENV", "Envelope"},
		{soap.SOAPNS, "SOAP-ENV", "Body"},
		{soap.XMLANS, "", "ExecuteResponse"},
		{soap.XMLANS, "", "return"},
		{soap.MDDataSetNS, "", "root"},
	}
}

func maybeRebaseMDDataSetBodyQNames(w *soap.DirectBinXMLWriter) error {
	if !envBool("PIV_XMLA_BINXML_FLUSH_HOT_QNAMES", false) {
		return nil
	}
	if err := w.FlushDefinedNames(); err != nil {
		return err
	}
	for _, qname := range mdDataSetHotBodyQNames() {
		if err := w.PredefineQName(qname.ns, qname.prefix, qname.local); err != nil {
			return err
		}
	}
	return nil
}

func directEmitOlapInfo(
	w *soap.DirectBinXMLWriter,
	cube *model.CubeConfig,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	cellProps map[string]struct{},
	layout axisRenderLayout,
) error {
	if err := directStartElement(w, soap.MDDataSetNS, "OlapInfo"); err != nil {
		return err
	}
	if err := directStartElement(w, soap.MDDataSetNS, "CubeInfo"); err != nil {
		return err
	}
	if err := directStartElement(w, soap.MDDataSetNS, "Cube"); err != nil {
		return err
	}
	cubeName := ""
	if cube != nil {
		cubeName = cube.Name
	}
	if err := directSimpleElement(w, soap.MDDataSetNS, "CubeName", cubeName); err != nil {
		return err
	}
	if err := directEndElement(w, soap.MDDataSetNS, "Cube"); err != nil {
		return err
	}
	if err := directEndElement(w, soap.MDDataSetNS, "CubeInfo"); err != nil {
		return err
	}
	if err := directStartElement(w, soap.MDDataSetNS, "AxesInfo"); err != nil {
		return err
	}
	if err := directEmitAxisInfo(w, "Axis0", layout.Axis0Hierarchies, dimensionProps, dimensionPropAxes); err != nil {
		return err
	}
	if len(layout.Axis1Tuples) > 0 {
		if err := directEmitAxisInfo(w, "Axis1", layout.Axis1Hierarchies, dimensionProps, dimensionPropAxes); err != nil {
			return err
		}
	}
	if len(layout.SlicerMembers) > 0 {
		if err := directEmitAxisInfo(w, "SlicerAxis", layout.SlicerHierarchies, dimensionProps, dimensionPropAxes); err != nil {
			return err
		}
	}
	if err := directEndElement(w, soap.MDDataSetNS, "AxesInfo"); err != nil {
		return err
	}
	if err := directStartElement(w, soap.MDDataSetNS, "CellInfo"); err != nil {
		return err
	}
	if _, ok := cellProps["VALUE"]; ok {
		if err := directEmptyElement(w, soap.MDDataSetNS, "Value", xmlAttr("", "name", "VALUE")); err != nil {
			return err
		}
	}
	if _, ok := cellProps["FORMATTED_VALUE"]; ok {
		if err := directEmptyElement(w, soap.MDDataSetNS, "FmtValue", xmlAttr("", "name", "FORMATTED_VALUE")); err != nil {
			return err
		}
	}
	if _, ok := cellProps["FORMAT_STRING"]; ok {
		if err := directStartElement(w, soap.MDDataSetNS, "FormatString", xmlAttr("", "name", "FORMAT_STRING")); err != nil {
			return err
		}
		if err := directSimpleElement(w, soap.MDDataSetNS, "Default", "Standard"); err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "FormatString"); err != nil {
			return err
		}
	}
	if err := directEndElement(w, soap.MDDataSetNS, "CellInfo"); err != nil {
		return err
	}
	return directEndElement(w, soap.MDDataSetNS, "OlapInfo")
}

func directEmitAxisInfo(
	w *soap.DirectBinXMLWriter,
	axisName string,
	hierarchies []string,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
) error {
	if err := directStartElement(w, soap.MDDataSetNS, "AxisInfo", xmlAttr("", "name", axisName)); err != nil {
		return err
	}
	for _, hierarchy := range uniqueOrdered(hierarchies) {
		if err := directStartElement(w, soap.MDDataSetNS, "HierarchyInfo", xmlAttr("", "name", hierarchy)); err != nil {
			return err
		}
		props := []struct {
			local string
			name  string
		}{
			{"UName", hierarchy + ".[MEMBER_UNIQUE_NAME]"},
			{"Caption", hierarchy + ".[MEMBER_CAPTION]"},
			{"LName", hierarchy + ".[LEVEL_UNIQUE_NAME]"},
			{"LNum", hierarchy + ".[LEVEL_NUMBER]"},
			{"DisplayInfo", hierarchy + ".[DISPLAY_INFO]"},
		}
		for _, prop := range props {
			if err := directEmptyElement(w, soap.MDDataSetNS, prop.local, xmlAttr("", "name", prop.name)); err != nil {
				return err
			}
		}
		if hierarchy != "[Measures]" && shouldEmitDimensionPropsForAxis(axisName, dimensionPropAxes) {
			for _, prop := range dimensionProps {
				propDef := axisInfoDimensionProperty(prop, hierarchy)
				if err := directEmptyElement(w, soap.MDDataSetNS, propDef.local, xmlAttr("", "name", propDef.name), xmlAttr("", "type", "xsd:string")); err != nil {
					return err
				}
			}
		}
		if err := directEndElement(w, soap.MDDataSetNS, "HierarchyInfo"); err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "AxisInfo")
}

func (d *directOneAxisMDDataSet) directEmitAxes(w *soap.DirectBinXMLWriter, dimensionProps []string) error {
	if err := directStartElement(w, soap.MDDataSetNS, "Axes"); err != nil {
		return err
	}
	switch d.axis {
	case visibleAxisLimitAxis0:
		if err := d.directEmitAxisEntries(w, "Axis0", dimensionProps); err != nil {
			return err
		}
	case visibleAxisLimitAxis1:
		if err := directEmitAxisTuples(w, "Axis0", compactTupleSliceMemberUniqueNames(d.axis0Tuples, d.sessionID), dimensionProps); err != nil {
			return err
		}
		if err := d.directEmitAxisEntries(w, "Axis1", dimensionProps); err != nil {
			return err
		}
	}
	if len(d.slicerMembers) > 0 {
		if err := directStartElement(w, soap.MDDataSetNS, "Axis", xmlAttr("", "name", "SlicerAxis")); err != nil {
			return err
		}
		if err := directStartElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		if err := directStartElement(w, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		members := compactMemberSliceUniqueNames(d.slicerMembers, d.sessionID)
		for _, member := range members {
			if err := directEmitMember(w, member, nil); err != nil {
				return err
			}
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Axis"); err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "Axes")
}

func directEmitLayoutAxes(w *soap.DirectBinXMLWriter, layout axisRenderLayout, dimensionProps []string, opts renderOptions) error {
	if err := directStartElement(w, soap.MDDataSetNS, "Axes"); err != nil {
		return err
	}
	if err := directEmitAxisTuples(w, "Axis0", layout.Axis0Tuples, dimensionProps); err != nil {
		return err
	}
	if len(layout.Axis1Tuples) > 0 {
		var plan *normalizedAxis
		if opts.normalizeAxis {
			plan = planNormalizedAxis(layout.Axis1Tuples)
		}
		if plan != nil {
			if err := plan.write(w, layout.Axis1Tuples, dimensionProps, opts); err != nil {
				return err
			}
		} else if err := directEmitAxisTuples(w, "Axis1", layout.Axis1Tuples, dimensionProps); err != nil {
			return err
		}
	}
	if len(layout.SlicerMembers) > 0 {
		if err := directStartElement(w, soap.MDDataSetNS, "Axis", xmlAttr("", "name", "SlicerAxis")); err != nil {
			return err
		}
		if err := directStartElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		if err := directStartElement(w, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		for _, member := range layout.SlicerMembers {
			if err := directEmitMember(w, member, nil); err != nil {
				return err
			}
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Axis"); err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "Axes")
}

func directEmitAxisTuples(w *soap.DirectBinXMLWriter, axisName string, tuples []axisRenderTuple, dimensionProps []string) error {
	if err := directStartElement(w, soap.MDDataSetNS, "Axis", xmlAttr("", "name", axisName)); err != nil {
		return err
	}
	if err := directStartElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
		return err
	}
	if handled, err := directEmitParallelBinXMLTiles(w, "axis_tuples_"+axisName, len(tuples), renderOptions{}, func(tile *soap.DirectBinXMLWriter, from int, to int) error {
		for idx := from; idx < to; idx++ {
			tuple := tuples[idx]
			if err := directStartElement(tile, soap.MDDataSetNS, "Tuple"); err != nil {
				return err
			}
			for _, member := range tuple.Members {
				if err := directEmitMember(tile, member, dimensionProps, true); err != nil {
					return err
				}
			}
			if err := directEndElement(tile, soap.MDDataSetNS, "Tuple"); err != nil {
				return err
			}
		}
		return nil
	}); handled {
		if err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		return directEndElement(w, soap.MDDataSetNS, "Axis")
	}
	for _, tuple := range tuples {
		if err := directStartElement(w, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		for _, member := range tuple.Members {
			if err := directEmitMember(w, member, dimensionProps, true); err != nil {
				return err
			}
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
	}
	if err := directEndElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
		return err
	}
	return directEndElement(w, soap.MDDataSetNS, "Axis")
}

func (d *directOneAxisMDDataSet) directEmitAxisEntries(w *soap.DirectBinXMLWriter, axisName string, dimensionProps []string) error {
	if err := directStartElement(w, soap.MDDataSetNS, "Axis", xmlAttr("", "name", axisName)); err != nil {
		return err
	}
	if err := directStartElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
		return err
	}
	if handled, err := directEmitParallelBinXMLTiles(w, "axis_entries_"+axisName, len(d.entries), d.renderOptions, func(tile *soap.DirectBinXMLWriter, from int, to int) error {
		for ordinal := from; ordinal < to; ordinal++ {
			if ordinal%1024 == 0 {
				if err := d.renderOptions.checkCancelled(); err != nil {
					return err
				}
			}
			if err := d.directEmitAxisEntryTuple(tile, d.entries[ordinal], dimensionProps); err != nil {
				return err
			}
		}
		return nil
	}); handled {
		if err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		return directEndElement(w, soap.MDDataSetNS, "Axis")
	}
	for ordinal := range d.entries {
		if ordinal%1024 == 0 {
			if err := d.renderOptions.checkCancelled(); err != nil {
				return err
			}
		}
		if err := d.directEmitAxisEntryTuple(w, d.entries[ordinal], dimensionProps); err != nil {
			return err
		}
	}
	if err := directEndElement(w, soap.MDDataSetNS, "Tuples"); err != nil {
		return err
	}
	return directEndElement(w, soap.MDDataSetNS, "Axis")
}

func (d *directOneAxisMDDataSet) directEmitAxisEntryTuple(w *soap.DirectBinXMLWriter, entry directAxisEntry, dimensionProps []string) error {
	if err := directStartElement(w, soap.MDDataSetNS, "Tuple"); err != nil {
		return err
	}
	for idx, dim := range d.dims {
		value := tupleNilSentinel
		if idx < len(entry.key) {
			value = entry.key[idx]
		}
		info := 0
		if idx < len(entry.displayInfo) {
			info = entry.displayInfo[idx]
		}
		member := d.directAxisMember(idx, dim, value, info)
		if err := directEmitMember(w, member, dimensionProps); err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "Tuple")
}

func compactMemberUniqueName(member axisRenderMember, sessionID string) axisRenderMember {
	if !compactMemberUniqueNamesEnabled() || !canCompactMemberUniqueName(member) {
		return member
	}
	member.UName = compactMemberNames.compact(sessionID, member.Hierarchy, member.UName)
	return member
}

func directEmitMember(w *soap.DirectBinXMLWriter, member axisRenderMember, dimensionProps []string, includeHierarchyAttr ...bool) error {
	includeHierarchy := true
	if len(includeHierarchyAttr) > 0 {
		includeHierarchy = includeHierarchyAttr[0]
	}
	if envBool("PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR", true) {
		includeHierarchy = false
	}
	attrs := []xml.Attr(nil)
	if includeHierarchy {
		attrs = append(attrs, xmlAttr("", "Hierarchy", member.Hierarchy))
	}
	if err := directStartElement(w, soap.MDDataSetNS, "Member", attrs...); err != nil {
		return err
	}
	cacheMemberText := directCacheMemberText(member)
	if err := directMemberTextElement(w, "UName", member.UName, cacheMemberText); err != nil {
		return err
	}
	if err := directMemberTextElement(w, "Caption", member.Caption, cacheMemberText); err != nil {
		return err
	}
	if !envBool("PIV_XMLA_BINXML_OMIT_MEMBER_LNAME", true) {
		if err := directSimpleElement(w, soap.MDDataSetNS, "LName", member.LName); err != nil {
			return err
		}
	}
	if err := directStartElement(w, soap.MDDataSetNS, "LNum"); err != nil {
		return err
	}
	if err := w.AtomicUnsignedInt(uint32(member.LNum)); err != nil {
		return err
	}
	if err := directEndElement(w, soap.MDDataSetNS, "LNum"); err != nil {
		return err
	}
	if member.DisplayInfo != 0 || !envBool("PIV_XMLA_BINXML_OMIT_ZERO_DISPLAY_INFO", false) {
		if err := directStartElement(w, soap.MDDataSetNS, "DisplayInfo"); err != nil {
			return err
		}
		if err := w.AtomicUnsignedInt(uint32(member.DisplayInfo)); err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "DisplayInfo"); err != nil {
			return err
		}
	}
	if !member.IsMeasure {
		for _, prop := range dimensionProps {
			switch prop {
			case "PARENT_UNIQUE_NAME":
				if member.LNum > 0 {
					if err := directSimpleElement(w, soap.MDDataSetNS, "PARENT_UNIQUE_NAME", member.Hierarchy+".[All]"); err != nil {
						return err
					}
				}
			case "HIERARCHY_UNIQUE_NAME":
				if err := directSimpleElement(w, soap.MDDataSetNS, "HIERARCHY_UNIQUE_NAME", member.Hierarchy); err != nil {
					return err
				}
			case "MEMBER_UNIQUE_NAME":
				if err := directSimpleElement(w, soap.MDDataSetNS, "MEMBER_UNIQUE_NAME", member.UName); err != nil {
					return err
				}
			case "MEMBER_CAPTION":
				if err := directSimpleElement(w, soap.MDDataSetNS, "MEMBER_CAPTION", member.Caption); err != nil {
					return err
				}
			case "MEMBER_TYPE":
				memberType := "1"
				if member.LNum == 0 {
					memberType = "2"
				}
				if err := directStartElement(w, soap.MDDataSetNS, "MEMBER_TYPE"); err != nil {
					return err
				}
				if err := w.AtomicUnsignedInt(uint32(parseMemberType(memberType))); err != nil {
					return err
				}
				if err := directEndElement(w, soap.MDDataSetNS, "MEMBER_TYPE"); err != nil {
					return err
				}
			}
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "Member")
}

// directCacheMemberText reports whether member strings go through the BINXML
// text dictionary. Always on: the uncached-leaf-text experiment lost.
func directCacheMemberText(axisRenderMember) bool {
	return true
}

func directMemberTextElement(w *soap.DirectBinXMLWriter, local string, text string, cacheText bool) error {
	if err := directStartElement(w, soap.MDDataSetNS, local); err != nil {
		return err
	}
	if text != "" {
		var err error
		if cacheText {
			err = w.Text(text)
		} else {
			err = w.TextUncached(text)
		}
		if err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, local)
}

func (d *directOneAxisMDDataSet) directEmitCellData(w *soap.DirectBinXMLWriter) error {
	if err := directStartElement(w, soap.MDDataSetNS, "CellData"); err != nil {
		return err
	}
	_, valueRequested := d.cellProps["VALUE"]
	_, formattedRequested := d.cellProps["FORMATTED_VALUE"]
	if handled, err := directEmitParallelBinXMLTiles(w, "cell_data_direct", len(d.entries), d.renderOptions, func(tile *soap.DirectBinXMLWriter, from int, to int) error {
		for ordinal := from; ordinal < to; ordinal++ {
			if ordinal%1024 == 0 {
				if err := d.renderOptions.checkCancelled(); err != nil {
					return err
				}
			}
			if err := directEmitCellValue(tile, ordinal, d.entries[ordinal].value, valueRequested, formattedRequested); err != nil {
				return err
			}
		}
		return nil
	}); handled {
		if err != nil {
			return err
		}
		return directEndElement(w, soap.MDDataSetNS, "CellData")
	}
	for ordinal, entry := range d.entries {
		if ordinal%1024 == 0 {
			if err := d.renderOptions.checkCancelled(); err != nil {
				return err
			}
		}
		if err := directEmitCellValue(w, ordinal, entry.value, valueRequested, formattedRequested); err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "CellData")
}

func directEmitLayoutCellData(w *soap.DirectBinXMLWriter, layout axisRenderLayout, cellProps map[string]struct{}, suppressCells bool, renderOpts renderOptions) error {
	if err := directStartElement(w, soap.MDDataSetNS, "CellData"); err != nil {
		return err
	}
	if suppressCells {
		return directEndElement(w, soap.MDDataSetNS, "CellData")
	}
	_, valueRequested := cellProps["VALUE"]
	_, formattedRequested := cellProps["FORMATTED_VALUE"]
	if handled, err := directEmitParallelBinXMLTiles(w, "cell_data_layout", len(layout.CellValues), renderOpts, func(tile *soap.DirectBinXMLWriter, from int, to int) error {
		for ordinal := from; ordinal < to; ordinal++ {
			if ordinal%1024 == 0 {
				if err := renderOpts.checkCancelled(); err != nil {
					return err
				}
			}
			if err := directEmitCellValue(tile, ordinal, layout.CellValues[ordinal], valueRequested, formattedRequested); err != nil {
				return err
			}
		}
		return nil
	}); handled {
		if err != nil {
			return err
		}
		return directEndElement(w, soap.MDDataSetNS, "CellData")
	}
	for ordinal, value := range layout.CellValues {
		if ordinal%1024 == 0 {
			if err := renderOpts.checkCancelled(); err != nil {
				return err
			}
		}
		if err := directEmitCellValue(w, ordinal, value, valueRequested, formattedRequested); err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "CellData")
}

func directEmitCellValue(w *soap.DirectBinXMLWriter, ordinal int, value any, valueRequested bool, formattedRequested bool) error {
	if value == nil {
		return nil
	}
	if err := directStartCellElement(w, ordinal); err != nil {
		return err
	}
	if valueRequested {
		attrs := []xml.Attr(nil)
		if !envBool("PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE", true) {
			attrs = append(attrs, xmlAttr(xmlSchemaInstanceNS, "type", directXSDTypeForValue(value)))
		}
		if err := directStartElement(w, soap.MDDataSetNS, "Value", attrs...); err != nil {
			return err
		}
		if err := directEmitAtomicValue(w, value); err != nil {
			return err
		}
		if err := directEndElement(w, soap.MDDataSetNS, "Value"); err != nil {
			return err
		}
	}
	if formattedRequested {
		_, valueText := xmlValueTypeAndText(value)
		if err := directSimpleElement(w, soap.MDDataSetNS, "FmtValue", valueText); err != nil {
			return err
		}
	}
	return directEndElement(w, soap.MDDataSetNS, "Cell")
}

func directStartCellElement(w *soap.DirectBinXMLWriter, ordinal int) error {
	return directStartElement(w, soap.MDDataSetNS, "Cell", xmlAttr("", "CellOrdinal", strconv.Itoa(ordinal)))
}

func directXSDTypeForValue(value any) string {
	switch value.(type) {
	case bool:
		return "xsd:boolean"
	case string, []byte:
		xsdType, _ := xmlValueTypeAndText(value)
		return xsdType
	default:
		return "xsd:double"
	}
}

func directEmitAtomicValue(w *soap.DirectBinXMLWriter, value any) error {
	switch v := value.(type) {
	case int:
		return w.AtomicFloat64(float64(v))
	case int8:
		return w.AtomicFloat64(float64(v))
	case int16:
		return w.AtomicFloat64(float64(v))
	case int32:
		return w.AtomicFloat64(float64(v))
	case int64:
		return w.AtomicFloat64(float64(v))
	case uint:
		return w.AtomicFloat64(float64(v))
	case uint8:
		return w.AtomicFloat64(float64(v))
	case uint16:
		return w.AtomicFloat64(float64(v))
	case uint32:
		return w.AtomicFloat64(float64(v))
	case uint64:
		return w.AtomicFloat64(float64(v))
	case float32:
		return w.AtomicFloat64(float64(v))
	case float64:
		return w.AtomicFloat64(v)
	case bool:
		return w.AtomicBool(v)
	case string:
		return directEmitStringAtomicValue(w, v)
	case []byte:
		return directEmitStringAtomicValue(w, string(v))
	default:
		_, text := xmlValueTypeAndText(value)
		return w.Text(text)
	}
}

func directEmitStringAtomicValue(w *soap.DirectBinXMLWriter, value string) error {
	xsdType, text := xmlValueTypeAndText(value)
	switch xsdType {
	case "xsd:double":
		value, err := parseDirectFloat(text)
		if err == nil {
			return w.AtomicFloat64(value)
		}
	case "xsd:boolean":
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "1", "true":
			return w.AtomicBool(true)
		case "0", "false":
			return w.AtomicBool(false)
		}
	}
	return w.Text(text)
}

func parseDirectFloat(text string) (float64, error) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "nan", "+nan", "-nan":
		return math.NaN(), nil
	case "inf", "+inf", "infinity", "+infinity":
		return math.Inf(1), nil
	case "-inf", "-infinity":
		return math.Inf(-1), nil
	default:
		return strconv.ParseFloat(strings.TrimSpace(text), 64)
	}
}

func directBinaryExecuteSessionHeader(w *soap.DirectBinXMLWriter, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	if err := directStartElement(w, soap.SOAPNS, "Header"); err != nil {
		return err
	}
	if err := directStartElement(w, soap.XMLANS, "Session", xmlAttr("", "SessionId", sessionID), xmlNSAttr("", soap.XMLANS)); err != nil {
		return err
	}
	if err := directEndElement(w, soap.XMLANS, "Session"); err != nil {
		return err
	}
	return directEndElement(w, soap.SOAPNS, "Header")
}

func directSimpleElement(w *soap.DirectBinXMLWriter, ns string, local string, text string, attrs ...xml.Attr) error {
	if err := directStartElement(w, ns, local, attrs...); err != nil {
		return err
	}
	if text != "" {
		if err := w.Text(text); err != nil {
			return err
		}
	}
	return directEndElement(w, ns, local)
}

func directEmptyElement(w *soap.DirectBinXMLWriter, ns string, local string, attrs ...xml.Attr) error {
	if err := directStartElement(w, ns, local, attrs...); err != nil {
		return err
	}
	return directEndElement(w, ns, local)
}

func directStartElement(w *soap.DirectBinXMLWriter, ns string, local string, attrs ...xml.Attr) error {
	return w.StartElement(ns, local, attrs...)
}

func directEndElement(w *soap.DirectBinXMLWriter, ns string, local string) error {
	return w.EndElement(ns, local)
}
