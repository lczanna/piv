package execute

import (
	"log"
	"strconv"
	"strings"

	"piv/internal/xmla/soap"
)

// MS-SSAS 2.2.4.1.1.2.1.1.6. Only opt in when the client explicitly
// negotiates AXIS_NORMALIZATION. Keep the original tuple order and the
// cell ordinals. Each hierarchy has a separate zero-based lookup.
const normalizedNS = "http://schemas.microsoft.com/analysisservices/2003/xmla"

func NormalizeAxisRequested(properties map[string]string) bool {
	if !envBool("PIV_XMLA_BINXML_NORMALIZE_AXIS", false) {
		return false
	}
	flags, err := strconv.ParseUint(strings.TrimSpace(properties["DbpropMsmdOptimizeResponse"]), 10, 32)
	return err == nil && flags&1 != 0
}

type normalizedAxis struct {
	members [2][]axisRenderMember
	refs    [][2]int
}

func planNormalizedAxis(tuples []axisRenderTuple) *normalizedAxis {
	// Limit the experiment to bounded two-field row previews. For a largely
	// unique axis, the additional references can cost more than they save.
	if len(tuples) < 256 || len(tuples) > 20000 || len(tuples[0].Members) != 2 {
		return nil
	}
	var plan normalizedAxis
	plan.refs = make([][2]int, len(tuples))
	index := [2]map[string]int{{}, {}}
	for i, t := range tuples {
		if len(t.Members) != 2 {
			return nil
		}
		for j, m := range t.Members {
			if m.Hierarchy == "" || m.UName == "" || m.IsMeasure || m.Hierarchy != tuples[0].Members[j].Hierarchy || m.Hierarchy == tuples[0].Members[1-j].Hierarchy {
				return nil
			}
			// Display flags belong to the position, not the shared member.
			m.DisplayInfo = 0
			ordinal, ok := index[j][m.UName]
			if !ok {
				ordinal = len(plan.members[j])
				index[j][m.UName] = ordinal
				plan.members[j] = append(plan.members[j], m)
			} else if m != plan.members[j][ordinal] {
				return nil
			}
			plan.refs[i][j] = ordinal
		}
	}
	if len(plan.members[0])+len(plan.members[1]) > len(tuples)*5/4 {
		return nil
	}
	return &plan
}

func (plan *normalizedAxis) write(w *soap.DirectBinXMLWriter, tuples []axisRenderTuple, props []string, opts renderOptions) error {
	if envBool("PIV_XMLA_LOG_EXECUTE_STAGES", false) {
		log.Printf("XMLA normalized_axis tuples=%d members=%d", len(tuples), len(plan.members[0])+len(plan.members[1]))
	}
	if err := w.StartElementAttr(soap.MDDataSetNS, "Axis", "name", "Axis1"); err != nil {
		return err
	}
	if err := w.StartElement(normalizedNS, "NormTupleSet", xmlNSAttr("msxmla", normalizedNS)); err != nil {
		return err
	}
	start := func(tag string) error { return w.StartElementNoAttrs(normalizedNS, tag) }
	end := func(tag string) error { return w.EndElement(normalizedNS, tag) }
	integer := func(tag string, value int) error {
		if err := start(tag); err != nil {
			return err
		}
		if err := w.AtomicInt32(int32(value)); err != nil {
			return err
		}
		return end(tag)
	}
	if err := start("NormTuples"); err != nil {
		return err
	}
	for i, row := range plan.refs {
		if i%512 == 0 {
			if err := opts.checkCancelled(); err != nil {
				return err
			}
		}
		if err := start("NormTuple"); err != nil {
			return err
		}
		for j, ordinal := range row {
			if err := start("MemberRef"); err != nil {
				return err
			}
			if err := integer("MemberOrdinal", ordinal); err != nil {
				return err
			}
			if flags := tuples[i].Members[j].DisplayInfo; flags != 0 {
				if err := integer("MemberDispInfo", flags); err != nil {
					return err
				}
			}
			if err := end("MemberRef"); err != nil {
				return err
			}
		}
		if err := end("NormTuple"); err != nil {
			return err
		}
	}
	if err := end("NormTuples"); err != nil {
		return err
	}
	if err := start("MembersLookup"); err != nil {
		return err
	}
	for _, members := range plan.members {
		if err := w.StartElementAttr(soap.MDDataSetNS, "Members", "Hierarchy", members[0].Hierarchy); err != nil {
			return err
		}
		for i, m := range members {
			if i%512 == 0 {
				if err := opts.checkCancelled(); err != nil {
					return err
				}
			}
			if err := directEmitMember(w, m, props, false); err != nil {
				return err
			}
		}
		if err := w.EndElement(soap.MDDataSetNS, "Members"); err != nil {
			return err
		}
	}
	if err := end("MembersLookup"); err != nil {
		return err
	}
	if err := end("NormTupleSet"); err != nil {
		return err
	}
	return w.EndElement(soap.MDDataSetNS, "Axis")
}
