package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"piv/internal/filecube"
	"piv/internal/model"
)

func generateODC(cfg *model.CatalogConfig, host string, port int) (string, error) {
	if cfg == nil || len(cfg.Cubes) == 0 {
		return "", fmt.Errorf("cannot generate ODC without at least one cube")
	}
	cubeName := cfg.Cubes[0].Name
	catalogName := cfg.Catalog
	url := fmt.Sprintf("http://%s:%d/xmla", host, port)

	content := fmt.Sprintf(
		`<html xmlns:o="urn:schemas-microsoft-com:office:office" xmlns="http://www.w3.org/TR/REC-html40">
<head>
<meta http-equiv=Content-Type content="text/x-ms-odc; charset=utf-8">
<meta name=ProgId content=ODC.Cube>
<meta name=SourceType content=OLEDB>
<meta name=Catalog content=%s>
<meta name=Table content=%s>
<o:DocumentProperties><o:Name>%s PivotTable</o:Name></o:DocumentProperties>
<xml id=docprops></xml>
<xml id=msoaborede>
 <odc:OfficeDataConnection xmlns:odc="urn:schemas-microsoft-com:office:odc" xmlns="http://www.w3.org/TR/REC-html40">
  <odc:Connection odc:Type="OLEDB">
   <odc:ConnectionString>
    Provider=MSOLAP;
    Data Source=%s;
    Initial Catalog=%s;
    MDX Compatibility=1;
    Safety Options=2;
    MDX Missing Member Mode=Error;
   </odc:ConnectionString>
   <odc:CommandType>Cube</odc:CommandType>
   <odc:CommandText>%s</odc:CommandText>
  </odc:Connection>
 </odc:OfficeDataConnection>
</xml>
</head>
</html>`,
		xmlAttrEscape(catalogName),
		xmlAttrEscape(cubeName),
		xmlAttrEscape(cubeName),
		xmlAttrEscape(url),
		xmlAttrEscape(catalogName),
		xmlAttrEscape(cubeName),
	)

	dir := filepath.Join(os.TempDir(), "piv")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := strings.ReplaceAll(cubeName, " ", "_")
	if name == "" {
		name = "Model"
	}
	path := filepath.Join(dir, name+".odc")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func generateFileODC(filePath string, host string, port int) (string, error) {
	filePath = filepath.Clean(strings.TrimSpace(filePath))
	if filePath == "" {
		return "", fmt.Errorf("file path is required")
	}
	if port <= 0 {
		port = filecube.DefaultPort
	}
	if strings.TrimSpace(host) == "" {
		host = "localhost"
	}
	url := fmt.Sprintf("http://%s:%d/xmla", host, port)
	catalogName := "piv"
	displayName := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	if strings.TrimSpace(displayName) == "" {
		displayName = "Piv"
	}

	content := fmt.Sprintf(
		`<html xmlns:o="urn:schemas-microsoft-com:office:office" xmlns="http://www.w3.org/TR/REC-html40">
<head>
<meta http-equiv=Content-Type content="text/x-ms-odc; charset=utf-8">
<meta name=ProgId content=ODC.Cube>
<meta name=SourceType content=OLEDB>
<meta name=Catalog content=%s>
<meta name=Table content=%s>
<o:DocumentProperties><o:Name>%s PivotTable</o:Name></o:DocumentProperties>
<xml id=docprops></xml>
<xml id=msoaborede>
 <odc:OfficeDataConnection xmlns:odc="urn:schemas-microsoft-com:office:odc" xmlns="http://www.w3.org/TR/REC-html40">
  <odc:Connection odc:Type="OLEDB">
   <odc:ConnectionString>
    Provider=MSOLAP;
    Data Source=%s;
    Initial Catalog=%s;
    Cube=%s;
    MDX Compatibility=1;
    Safety Options=2;
    MDX Missing Member Mode=Error;
   </odc:ConnectionString>
   <odc:CommandType>Cube</odc:CommandType>
   <odc:CommandText>%s</odc:CommandText>
  </odc:Connection>
 </odc:OfficeDataConnection>
</xml>
</head>
</html>`,
		xmlAttrEscape(catalogName),
		xmlAttrEscape(filePath),
		xmlAttrEscape(displayName),
		xmlAttrEscape(url),
		xmlAttrEscape(catalogName),
		xmlAttrEscape(filePath),
		xmlAttrEscape(filePath),
	)

	dir := filepath.Join(os.TempDir(), "piv", "odc")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// Two files in different folders may share a name. Excel can read
	// the first ODC after the second launch has already started.
	id := sha256.Sum256([]byte(filePath + "\x00" + url))
	path := filepath.Join(dir, fmt.Sprintf("piv-%x.odc", id[:12]))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func openODC(path string, delay time.Duration) error {
	if delay <= 0 {
		return launchFile(path)
	}
	go func() {
		time.Sleep(delay)
		_ = launchFile(path)
	}()
	return nil
}

func xmlAttrEscape(value string) string {
	repl := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return repl.Replace(value)
}
