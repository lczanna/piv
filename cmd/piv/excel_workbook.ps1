# Embedded in Piv. Only the newly created workbook and Excel instance are
# owned by this command. Leave existing workbooks and Excel options alone.
$ErrorActionPreference = 'Stop'
$source = $env:PIV_OPEN_SOURCE
$url = $env:PIV_OPEN_URL
$mode = $env:PIV_OPEN_MODE
if (!$source -or !$url -or $mode -notin @('connected', 'fast')) { throw 'Missing Piv workbook settings' }
$excel = $null
$workbook = $null
try {
    $excel = New-Object -ComObject Excel.Application
    $workbook = $excel.Workbooks.Add(-4167)
    $sheet = $workbook.Worksheets.Item(1)
    # Quote the Cube property so a semicolon in a file name stays in the path.
    $cube = '"' + $source.Replace('"', '""') + '"'
    $str = 'OLEDB;Provider=MSOLAP.8;Data Source=' + $url + ';Initial Catalog=piv;Cube=' + $cube + ';MDX Compatibility=1;Safety Options=2;MDX Missing Member Mode=Error;Update Isolation Level=2;'
    $connection = $workbook.Connections.Add2('PivLocal', '', $str, $source, 1)
    $cache = $workbook.PivotCaches().Create(2, $connection)
    $pt = $cache.CreatePivotTable($sheet.Range('A3'), 'PivotTable1')
    $connection.OLEDBConnection.MaintainConnection = $true
    $cache.MaintainConnection = $true
    if (!$cache.IsConnected) { $cache.MakeConnection() }
    $active = $cache.ADOConnection
    if ($null -eq $active -or !$cache.IsConnected) { throw 'Excel did not keep the workbook connected' }
    if ($mode -eq 'fast') {
        $pt.HasAutoFormat = $false
        $pt.PreserveFormatting = $false
    }
    [void]$sheet.Range('A3').Select()
    try { $workbook.ShowPivotTableFieldList = $true } catch {}
    $excel.Visible = $true
} catch {
    $failure = $_.Exception.Message
    if ($null -ne $workbook) { try { $workbook.Close($false) } catch {} }
    if ($null -ne $excel) { try { $excel.Quit() } catch {} }
    [Console]::Error.WriteLine($failure)
    exit 1
}
