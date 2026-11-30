"""XML Namespace constants for XMLA protocol."""

SOAP_NS = "http://schemas.xmlsoap.org/soap/envelope/"
XMLA_NS = "urn:schemas-microsoft-com:xml-analysis"
ROWSET_NS = "urn:schemas-microsoft-com:xml-analysis:rowset"
XSD_NS = "http://www.w3.org/2001/XMLSchema"
XSI_NS = "http://www.w3.org/2001/XMLSchema-instance"
MDDATASET_NS = "urn:schemas-microsoft-com:xml-analysis:mddataset"

NSMAP = {"soap": SOAP_NS, "xmla": XMLA_NS, "xsd": XSD_NS, "xsi": XSI_NS}
ROWSET_NSMAP = {None: ROWSET_NS, "xsd": XSD_NS, "xsi": XSI_NS}
MDDATASET_NSMAP = {None: MDDATASET_NS, "xsd": XSD_NS, "xsi": XSI_NS}
