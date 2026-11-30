"""XMLA integration scenario tests."""

from .common import *

class TestNoDefaultMeasure:
    """The __Default measure should not be exposed in MDSCHEMA_MEASURES."""

    def test_no_default_measure_in_discovery(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_MEASURES"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        names = [r.findtext(f"{{{ROWSET_NS}}}MEASURE_NAME") for r in rows]
        assert "__Default measure" not in names
