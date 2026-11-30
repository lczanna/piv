"""
Create an Excel workbook with an OLAP PivotTable connected to piv server.

Uses COM automation to:
1. Create a workbook
2. Add an OLEDB connection
3. Create a PivotTable from that connection

Usage: uv run --python 3.11 python tools/create_excel.py [output_path] [xmla_url]
"""
import sys
import os
import time
import win32com.client


def create_pivot_workbook(
    output_path: str = None,
    xmla_url: str = "http://127.0.0.1:8080/xmla",
    catalog: str = "auto",
    cube: str = "Sample Sales",
):
    if output_path is None:
        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        artifacts_dir = os.path.join(root, "var", "log", "artifacts")
        os.makedirs(artifacts_dir, exist_ok=True)
        output_path = os.path.join(artifacts_dir, "Sample_Sales_PivotTable.xlsx")
    output_path = os.path.abspath(output_path)

    conn_string = (
        f"OLEDB;"
        f"Provider=MSOLAP.8;"
        f"Integrated Security=SSPI;"
        f"Persist Security Info=True;"
        f"Data Source={xmla_url};"
        f"Initial Catalog={catalog};"
        f"MDX Compatibility=1;"
        f"Safety Options=2;"
        f"MDX Missing Member Mode=Error;"
        f"Update Isolation Level=2"
    )

    print(f"Creating Excel workbook with OLAP connection...")
    print(f"  XMLA URL:  {xmla_url}")
    print(f"  Catalog:   {catalog}")
    print(f"  Cube:      {cube}")
    print(f"  Output:    {output_path}")

    excel = win32com.client.DispatchEx("Excel.Application")
    excel.Visible = True
    excel.DisplayAlerts = False

    try:
        wb = excel.Workbooks.Add()
        ws = wb.Worksheets(1)
        ws.Name = "PivotTable"

        # Create PivotCache directly from OLEDB connection string
        # SourceType=2 = xlExternal
        pc = wb.PivotCaches().Create(SourceType=2)
        pc.Connection = conn_string
        pc.CommandText = cube
        pc.CommandType = 1  # xlCmdCube

        print("  PivotCache created, creating PivotTable...")

        # Create PivotTable from cache
        pt = pc.CreatePivotTable(
            TableDestination=ws.Range("A3"),
            TableName="SalesPivot",
        )

        print("  PivotTable created successfully!")

        # Give Excel a moment to finish rendering
        time.sleep(2)

        wb.SaveAs(output_path, 51)
        print(f"  Saved to {output_path}")
        print("  Excel is open — drag fields from the PivotTable Fields pane!")

    except Exception as e:
        print(f"  Error: {e}")
        print()

        # Fallback: try saving with just the connection (no PivotTable)
        print("  Trying fallback: save with connection only...")
        try:
            conn_name = "PivConnection"
            wb.Connections.Add2(
                conn_name,
                "",
                conn_string,
                cube,
                1,  # xlCmdCube
            )
            wb.SaveAs(output_path, 51)
            print(f"  Saved to {output_path}")
            print("  Open it and go to Insert > PivotTable > From Other Sources > Existing Connections")
        except Exception as e2:
            print(f"  Fallback also failed: {e2}")
            try:
                wb.SaveAs(output_path, 51)
                print(f"  Saved empty workbook to {output_path}")
            except Exception:
                pass

    finally:
        excel.Visible = True


if __name__ == "__main__":
    out = sys.argv[1] if len(sys.argv) > 1 else None
    url = sys.argv[2] if len(sys.argv) > 2 else "http://127.0.0.1:8080/xmla"
    create_pivot_workbook(output_path=out, xmla_url=url)
