from tools import benchmark_execute_breakdown as mod


def test_parse_go_duration_ms_supports_mixed_units() -> None:
    assert mod._parse_go_duration_ms("2.801s") == 2801.0
    assert mod._parse_go_duration_ms("16ms") == 16.0
    assert mod._parse_go_duration_ms("1m2.5s") == 62500.0
    assert mod._parse_go_duration_ms("0s") == 0.0



def test_parse_execute_line_ignores_error_lines() -> None:
    line = (
        "2026/03/08 09:00:00 XMLA execute format=native total=1ms parse=0s prep=0s translate=0s "
        "sql=0s fetch=0s render=0s err=unknown cube: X mdx=SELECT ..."
    )
    assert mod._parse_execute_line(line) is None



def test_parse_server_log_and_combine_records(tmp_path) -> None:
    log_path = tmp_path / "server.err.log"
    log_path.write_text(
        "\n".join(
            [
                "2026/03/08 09:00:00 XMLA execute format=native total=877ms parse=0s prep=0s translate=0s sql=195ms fetch=16ms render=664ms mdx=SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Chicago Crimes]",
                "2026/03/08 09:00:00 XMLA http action=execute format=native status=200 request_bytes=200 response_bytes=1234 written_bytes=1234 streamed=1 read=1ms dispatch=877ms write=321ms total=1.199s mdx=SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Chicago Crimes]",
            ]
        ),
        encoding="utf-8",
    )
    execute_stages, http_stages = mod._parse_server_log(log_path)
    assert len(execute_stages) == 1
    assert len(http_stages) == 1

    client = mod.ClientTiming(
        label="row_count",
        mdx="SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Chicago Crimes]",
        fmt="native",
        pass_index=2,
        status=200,
        response_bytes=1234,
        headers_ms=910.0,
        body_ms=330.0,
        total_ms=1240.0,
    )
    combined = mod._combine_records([client], execute_stages, http_stages)
    assert len(combined) == 1
    record = combined[0]
    assert record.server_sql_ms == 195.0
    assert record.server_fetch_ms == 16.0
    assert record.server_render_ms == 664.0
    assert record.server_http_write_ms == 321.0
    assert record.server_http_total_ms == 1199.0
    assert record.client_minus_server_ms == 41.0


def test_coalesce_log_entries_preserves_wrapped_mdx_lines() -> None:
    text = "\n".join(
        [
            "2026/03/08 09:00:00 XMLA execute format=native total=877ms parse=0s prep=0s translate=0s sql=195ms fetch=16ms render=664ms",
            "mdx=SELECT NON EMPTY CrossJoin(",
            "{[Chicago Crimes].[Arrest].[Arrest].MEMBERS},",
            "{[Chicago Crimes].[Beat].[Beat].MEMBERS}) ON ROWS FROM [Chicago Crimes]",
            "2026/03/08 09:00:01 XMLA http action=execute format=native status=200 request_bytes=200 response_bytes=1234 written_bytes=1234 streamed=1 read=1ms dispatch=877ms write=321ms total=1.199s",
            "mdx=SELECT NON EMPTY CrossJoin(",
            "{[Chicago Crimes].[Arrest].[Arrest].MEMBERS},",
            "{[Chicago Crimes].[Beat].[Beat].MEMBERS}) ON ROWS FROM [Chicago Crimes]",
        ]
    )

    entries = mod._coalesce_log_entries(text)

    assert len(entries) == 2
    execute_stage = mod._parse_execute_line(entries[0])
    http_stage = mod._parse_http_line(entries[1])
    assert execute_stage is not None
    assert http_stage is not None
    assert execute_stage.mdx == http_stage.mdx

