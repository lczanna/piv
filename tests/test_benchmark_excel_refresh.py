from tools import benchmark_excel_refresh as mod


class _Dummy:
    pass


class _RejectingDummy:
    def __setattr__(self, name, value):
        raise RuntimeError("rejected")


def test_parse_row_fields() -> None:
    assert mod._parse_row_fields("Arrest, Beat ,Block") == ["Arrest", "Beat", "Block"]


def test_parse_row_fields_rejects_empty() -> None:
    try:
        mod._parse_row_fields(" , ")
    except ValueError as exc:
        assert "must not be empty" in str(exc)
    else:
        raise AssertionError("expected ValueError for empty row field list")


def test_parse_column_fields_allows_empty() -> None:
    assert mod._parse_column_fields(" , ") == []
    assert mod._parse_column_fields("region, month") == ["region", "month"]


def test_parse_filter_fields_allows_empty() -> None:
    assert mod._parse_filter_fields(" , ") == []
    assert mod._parse_filter_fields("Data Limit") == ["Data Limit"]


def test_parse_measures() -> None:
    assert mod._parse_measures("Revenue, Quantity") == ["Revenue", "Quantity"]
    try:
        mod._parse_measures(" , ")
    except ValueError as exc:
        assert "measure list must not be empty" in str(exc)
    else:
        raise AssertionError("expected ValueError for empty measure list")


def test_parse_filter_selections() -> None:
    assert mod._parse_filter_selections("Data Limit=Top 2000") == {
        "data limit": "Top 2000"
    }
    try:
        mod._parse_filter_selections("Data Limit")
    except ValueError as exc:
        assert "Field=Member" in str(exc)
    else:
        raise AssertionError("expected ValueError for malformed filter selection")


def test_data_limit_filter_selection_candidates_prefer_canonical_unique_name() -> None:
    assert mod._filter_selection_member_candidates(
        "Data Limit",
        "[Data Limit].[Data Limit].[Data Limit]",
        "Top 2000",
    )[:2] == [
        "[Data Limit].[Data Limit].&[Top 2000]",
        "[Data Limit].[Data Limit].[Data Limit].&[Top 2000]",
    ]
    assert mod._filter_selection_member_candidates(
        "Data Limit",
        "[Data Limit].[Data Limit]",
        "All",
    )[0] == "[Data Limit].[Data Limit].[All]"
    assert mod._filter_selection_member_candidates(
        "Data Limit",
        "[Data Limit].[Data Limit]",
        "Full data",
    )[:2] == [
        "[Data Limit].[Data Limit].&[Full data]",
        "[Data Limit].[Data Limit].[Data Limit].&[Full data]",
    ]


def test_cube_field_candidates() -> None:
    assert mod._cube_field_candidates("Chicago Crimes", "Beat") == [
        "[Chicago Crimes].[Beat].[Beat]",
        "[Chicago Crimes].[Beat]",
        "[Beat].[Beat]",
        "[Beat]",
    ]
    assert mod._cube_field_candidates("Chicago Crimes", "[Measures].[Row Count]") == [
        "[Measures].[Row Count]"
    ]


def test_filter_field_lookup_keys_include_excel_page_field_captions() -> None:
    assert mod._filter_field_lookup_keys("[Geography].[Country]", "[Geography].[Country]")[:4] == [
        "[Geography].[Country]",
        "Country",
        "[Country]",
        "Geography",
    ]
    keys = mod._filter_field_lookup_keys(
        "[Product].[Product Category].[Product Category]",
        "[Product].[Product Category].[Product Category]",
    )
    assert "Product Category" in keys
    assert "[Product Category]" in keys
    assert "[Product Category].[Product Category]" in keys


def test_filter_selection_for_field_accepts_caption_or_unique_name() -> None:
    selections = mod._parse_filter_selections("Country=JP;[Data Limit].[Data Limit]=Top 2000")
    assert (
        mod._filter_selection_for_field(
            selections,
            "[Geography].[Country]",
            "[Geography].[Country]",
        )
        == "JP"
    )
    assert (
        mod._filter_selection_for_field(
            selections,
            "Data Limit",
            "[Data Limit].[Data Limit]",
        )
        == "Top 2000"
    )


def test_find_filter_pivot_field_accepts_caption_after_olap_placement() -> None:
    country_field = _Dummy()
    data_limit_field = _Dummy()
    by_name = {
        "country": country_field,
        "data limit": data_limit_field,
    }

    assert (
        mod._find_filter_pivot_field(
            by_name,
            "[Geography].[Country]",
            "[Geography].[Country]",
        )
        is country_field
    )
    assert (
        mod._find_filter_pivot_field(
            by_name,
            "Data Limit",
            "[Data Limit].[Data Limit]",
        )
        is data_limit_field
    )


def test_measure_field_candidates() -> None:
    assert mod._measure_field_candidates("Revenue") == ["[Measures].[Revenue]"]
    assert mod._measure_field_candidates("[Measures].[Row Count]") == ["[Measures].[Row Count]"]


def test_set_attr_if_possible() -> None:
    obj = _Dummy()
    assert mod._set_attr_if_possible(obj, "ScreenUpdating", False)
    assert obj.ScreenUpdating is False
    assert not mod._set_attr_if_possible(_RejectingDummy(), "ScreenUpdating", False)


def test_is_excel_grand_total_label() -> None:
    assert mod._is_excel_grand_total_label(["Grand Total"])
    assert mod._is_excel_grand_total_label(["", "Grand Total"])
    assert not mod._is_excel_grand_total_label(["Others (2 rows not shown)"])
    assert not mod._is_excel_grand_total_label(["Grand Total", "Other"])


def test_apply_fast_excel_options_sets_non_visual_flags() -> None:
    excel = _Dummy()

    mod._apply_fast_excel_options(excel)

    assert excel.ScreenUpdating is False
    assert excel.EnableEvents is False
    assert excel.DisplayStatusBar is False
    assert excel.Calculation == mod.XL_CALCULATION_MANUAL


def test_refresh_time_includes_async_wait_and_excludes_cell_validation(monkeypatch) -> None:
    clock = 0.0

    class Pivot:
        def RefreshTable(self):
            nonlocal clock
            clock += 1

    class Excel:
        def CalculateUntilAsyncQueriesDone(self):
            nonlocal clock
            clock += 2

    def capture_shape(pt):
        nonlocal clock
        clock += 4
        return (5, 1003, 3, 1002)

    def capture_row(pt):
        nonlocal clock
        clock += 8
        return (["total"], [0] * 1002)

    monkeypatch.setattr(mod.time, "perf_counter", lambda: clock)
    monkeypatch.setattr(mod, "_capture_table_shape", capture_shape)
    monkeypatch.setattr(mod, "_capture_last_body_row", capture_row)
    refresh_ms, shape, row = mod._refresh_and_measure(Excel(), _Dummy(), Pivot(), "pivot-table")
    assert refresh_ms == 3000
    assert clock == 15
    assert shape == (5, 1003, 3, 1002)
    assert len(row[1]) == 1002


def test_refresh_and_measure_rejects_unknown_method() -> None:
    try:
        mod._refresh_and_measure(_Dummy(), _Dummy(), _Dummy(), "unknown")
    except ValueError as exc:
        assert "refresh method" in str(exc)
    else:
        raise AssertionError("expected ValueError for unknown refresh method")


def test_summarize_refresh_window_accumulates_http_and_execute_totals() -> None:
    text = "\n".join(
        [
            "2026/03/08 09:00:00 XMLA http action=discover request_type=MDSCHEMA_CUBES status=200 request_bytes=100 response_bytes=200 written_bytes=200 streamed=0 read=1ms dispatch=9ms write=2ms total=12ms",
            "2026/03/08 09:00:01 XMLA execute format=native total=877ms parse=0s prep=0s translate=0s sql=195ms fetch=16ms render=664ms mdx=SELECT LARGE FROM [Chicago Crimes]",
            "2026/03/08 09:00:01 XMLA execute_detail format=native layout=123ms axis_tuples=10ms row_display=0s data_limit=1ms cell_eval=5ms visible_cell_eval=4ms full_cell_eval=0s others_aggregate=1ms render_write=664ms axis0_full=65635 axis0_visible=50000 axis1_full=0 axis1_visible=0 data_limit_axis=axis0 hidden_tuples=15636 data_limit_fast=true mdx=SELECT LARGE FROM [Chicago Crimes]",
            "2026/03/08 09:00:01 XMLA transport action=execute format=native content_type=text/xml response_content_type=application/sx+xpress response_transport=binary_xpress user_agent=MSOLAP request_caps=1,1,0,1,1 response_caps=1,0,0,1,1",
            "2026/03/08 09:00:01 XMLA http action=execute format=native status=200 request_bytes=200 response_bytes=109730993 written_bytes=109730993 streamed=1 read=2ms dispatch=877ms write=154ms total=1.033s mdx=SELECT LARGE FROM [Chicago Crimes]",
            "2026/03/08 09:00:01 XMLA http_stream_detail action=execute format=native mode=binary_xpress write=154ms encode_or_buffer=100ms xpress_compress=40ms socket_write=14ms xpress_chunks=18 xpress_input_bytes=3000000 xpress_output_bytes=109730993 mdx=SELECT LARGE FROM [Chicago Crimes]",
            "2026/03/08 09:00:02 XMLA execute format=native total=17ms parse=0s prep=0s translate=0s sql=17ms fetch=0s render=0s mdx=SELECT SMALL FROM [Chicago Crimes]",
            "2026/03/08 09:00:02 XMLA transport action=execute format=native content_type=text/xml response_content_type=text/xml response_transport=text_xml user_agent=MSOLAP request_caps=1,1,0,1,1 response_caps=1,0,0,0,0",
            "2026/03/08 09:00:02 XMLA http action=execute format=native status=200 request_bytes=100 response_bytes=19520 written_bytes=19520 streamed=0 read=1ms dispatch=17ms write=1ms total=19ms mdx=SELECT SMALL FROM [Chicago Crimes]",
        ]
    )

    summary = mod._summarize_refresh_window(text)

    assert summary.request_count == 3
    assert summary.execute_count == 2
    assert summary.discover_count == 1
    assert summary.server_execute_total_ms == 894.0
    assert summary.server_execute_sql_ms == 212.0
    assert summary.server_execute_fetch_ms == 16.0
    assert summary.server_execute_render_ms == 664.0
    assert summary.server_http_read_ms == 4.0
    assert summary.server_http_dispatch_ms == 903.0
    assert summary.server_http_write_ms == 157.0
    assert summary.server_http_total_ms == 1064.0
    assert summary.server_execute_http_total_ms == 1052.0
    assert summary.server_non_execute_http_total_ms == 12.0
    assert summary.primary_native_request is not None
    assert summary.primary_native_request.response_bytes == 109730993
    assert summary.primary_native_request.response_content_type == "application/sx+xpress"
    assert summary.primary_native_request.response_transport == "binary_xpress"
    assert summary.primary_native_request.response_caps == "1,0,0,1,1"
    assert summary.primary_native_request.sql_ms == 195.0
    assert summary.primary_native_request.render_ms == 664.0
    assert summary.primary_native_request.http_total_ms == 1033.0
    assert summary.primary_native_request.layout_ms == 123.0
    assert summary.primary_native_request.axis_tuples_ms == 10.0
    assert summary.primary_native_request.data_limit_ms == 1.0
    assert summary.primary_native_request.cell_eval_ms == 5.0
    assert summary.primary_native_request.visible_cell_eval_ms == 4.0
    assert summary.primary_native_request.others_aggregate_ms == 1.0
    assert summary.primary_native_request.data_limit_axis == "axis0"
    assert summary.primary_native_request.hidden_tuples == 15636
    assert summary.primary_native_request.data_limit_fast is True
    assert summary.primary_native_request.encode_or_buffer_ms == 100.0
    assert summary.primary_native_request.xpress_compress_ms == 40.0
    assert summary.primary_native_request.socket_write_ms == 14.0
    assert summary.primary_native_request.xpress_chunks == 18
    assert summary.response_content_types == ["application/sx+xpress", "text/xml"]
    assert summary.response_transports == ["binary_xpress", "text_xml"]
    assert summary.execute_cache_hit_rate == 0.0


def test_summarize_refresh_window_matches_wrapped_execute_and_http_lines() -> None:
    text = "\n".join(
        [
            "2026/03/08 09:00:01 XMLA execute format=native total=1.399s parse=0s prep=0s translate=0s sql=182ms fetch=14ms render=1.203s",
            "mdx=SELECT NON EMPTY Hierarchize(",
            "DrilldownMember(",
            "CrossJoin({[Chicago Crimes].[Arrest].[All]}, {([Chicago Crimes].[Beat].[All],[Chicago Crimes].[Block].[All])}))",
            "WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE",
            "2026/03/08 09:00:01 XMLA http action=execute format=native status=200 request_bytes=1676 response_bytes=165181922 written_bytes=165181922 streamed=0 read=0s dispatch=1.427s write=28ms total=1.455s",
            "mdx=SELECT NON EMPTY Hierarchize(",
            "DrilldownMember(",
            "CrossJoin({[Chicago Crimes].[Arrest].[All]}, {([Chicago Crimes].[Beat].[All],[Chicago Crimes].[Block].[All])}))",
            "WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE",
        ]
    )

    summary = mod._summarize_refresh_window(text)

    assert summary.execute_count == 1
    assert summary.server_execute_total_ms == 1399.0
    assert summary.server_execute_sql_ms == 182.0
    assert summary.server_execute_fetch_ms == 14.0
    assert summary.server_execute_render_ms == 1203.0
    assert summary.primary_native_request is not None
    assert summary.primary_native_request.execute_total_ms == 1399.0
    assert summary.primary_native_request.render_ms == 1203.0


def test_summarize_refresh_window_does_not_consume_execute_cursor_on_blank_http_mdx() -> None:
    text = "\n".join(
        [
            "2026/03/08 09:00:00 XMLA execute format=native total=1.399s parse=0s prep=0s translate=0s sql=182ms fetch=14ms render=1.203s mdx=SELECT LARGE FROM [Chicago Crimes]",
            "2026/03/08 09:00:00 XMLA http action=execute format=native status=200 request_bytes=10 response_bytes=20 written_bytes=20 streamed=0 read=0s dispatch=0s write=0s total=0s",
            "2026/03/08 09:00:01 XMLA http action=execute format=native status=200 request_bytes=1676 response_bytes=165181922 written_bytes=165181922 streamed=0 read=0s dispatch=1.427s write=28ms total=1.455s mdx=SELECT LARGE FROM [Chicago Crimes]",
        ]
    )

    summary = mod._summarize_refresh_window(text)

    assert summary.execute_count == 2
    assert summary.server_execute_total_ms == 1399.0
    assert summary.primary_native_request is not None
    assert summary.primary_native_request.execute_total_ms == 1399.0


def test_summarize_refresh_window_handles_http_only_activity() -> None:
    text = (
        "2026/03/08 09:00:00 XMLA http action=discover request_type=MDSCHEMA_CUBES status=200 "
        "request_bytes=100 response_bytes=200 written_bytes=200 streamed=0 read=1ms dispatch=9ms write=2ms total=12ms"
    )

    summary = mod._summarize_refresh_window(text)

    assert summary.request_count == 1
    assert summary.execute_count == 0
    assert summary.discover_count == 1
    assert summary.server_execute_total_ms == 0.0
    assert summary.server_http_total_ms == 12.0
    assert summary.server_non_execute_http_total_ms == 12.0
    assert summary.primary_native_request is None
