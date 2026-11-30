from argparse import Namespace

from tools import benchmark_excel_matrix as mod


def test_generate_dataset_and_model(tmp_path) -> None:
    spec = mod.DatasetSpec(
        name="bench_unit",
        cube="Bench Unit",
        rows=3,
        regions=2,
        categories=2,
        products=2,
        channels=2,
        months=2,
        cities=2,
        customers=2,
        reps=2,
    )

    csv_path, model_path = mod.generate_dataset(tmp_path, spec, force=True)

    rows = csv_path.read_text(encoding="utf-8").splitlines()
    assert len(rows) == 4
    assert rows[0].startswith("region,product_category,product")
    model = model_path.read_text(encoding="utf-8")
    assert 'name: "Bench Unit"' in model
    assert 'table: "bench_unit"' in model
    assert 'name: "Revenue"' in model


def test_summarize_single_result_and_bottlenecks() -> None:
    payload = {
        "records": [
            {
                "excel_total_ms": 1000.0,
                "excel_only_ms": 700.0,
                "body_rows": 100,
                "body_cols": 4,
                "table_rows": 105,
                "table_cols": 6,
                "server_working_set_bytes": 10_000,
                "window": {
                    "server_http_total_ms": 300.0,
                    "server_execute_http_total_ms": 250.0,
                    "server_non_execute_http_total_ms": 50.0,
                    "primary_native_request": {
                        "response_bytes": 6_000_000,
                        "response_transport": "text_xml",
                        "response_content_type": "text/xml",
                        "http_total_ms": 250.0,
                        "sql_ms": 20.0,
                        "fetch_ms": 0.0,
                        "render_ms": 160.0,
                        "layout_ms": 70.0,
                        "axis_tuples_ms": 40.0,
                        "data_limit_ms": 5.0,
                        "cell_eval_ms": 50.0,
                        "visible_cell_eval_ms": 45.0,
                        "others_aggregate_ms": 4.0,
                        "render_write_ms": 160.0,
                        "encode_or_buffer_ms": 55.0,
                        "xpress_compress_ms": 0.0,
                        "socket_write_ms": 80.0,
                        "xpress_input_bytes": 0,
                        "xpress_output_bytes": 0,
                        "xpress_chunks": 0,
                        "hidden_tuples": 10,
                        "data_limit_fast": True,
                        "http_write_ms": 80.0,
                    },
                },
            }
        ]
    }

    metrics = mod.summarize_single_result(payload)

    assert metrics["excel_total_ms_median"] == 1000.0
    assert metrics["primary_response_bytes_median"] == 6_000_000.0
    assert metrics["primary_layout_ms_median"] == 70.0
    assert metrics["primary_cell_eval_ms_median"] == 50.0
    assert metrics["primary_encode_or_buffer_ms_median"] == 55.0
    assert metrics["primary_socket_write_ms_median"] == 80.0
    assert metrics["primary_hidden_tuples_median"] == 10.0
    assert metrics["primary_data_limit_fast_rate"] == 1.0
    assert metrics["primary_response_transports"] == ["text_xml"]
    metrics["excel_total_over_floor_ms"] = 850.0
    bottlenecks = mod.classify_bottlenecks(metrics)
    assert "excel_render_growth" in bottlenecks
    assert "server_render" in bottlenecks
    assert "layout" in bottlenecks
    assert "cell_eval" in bottlenecks
    assert "binxml_encode" in bottlenecks
    assert "socket_excel_consumption" in bottlenecks
    assert "transport_write" in bottlenecks
    assert "large_response" in bottlenecks


def test_transport_comparison_uses_text_xml_baseline() -> None:
    text = mod.CaseResult(
        case_id="a",
        dataset="d",
        scenario="s",
        transport="text_xml",
        status="passed",
        duration_seconds=1.0,
        output_json="",
        stdout_log="",
        stderr_log="",
        metrics={"excel_total_ms_median": 200.0},
    )
    binary = mod.CaseResult(
        case_id="b",
        dataset="d",
        scenario="s",
        transport="binary_xpress",
        status="passed",
        duration_seconds=1.0,
        output_json="",
        stdout_log="",
        stderr_log="",
        metrics={"excel_total_ms_median": 100.0},
    )

    comparisons = mod.transport_comparisons([text, binary])

    assert comparisons == [
        {
            "dataset": "d",
            "scenario": "s",
            "transport": "binary_xpress",
            "text_xml_ms": 200.0,
            "transport_ms": 100.0,
            "delta_ms": -100.0,
            "speedup": 2.0,
        }
    ]


def test_apply_floor_metrics_adds_over_floor_and_cells() -> None:
    result = mod.CaseResult(
        case_id="a",
        dataset="low_20k",
        scenario="rows_product",
        transport="text_xml",
        status="passed",
        duration_seconds=1.0,
        output_json="",
        stdout_log="",
        stderr_log="",
        metrics={
            "excel_total_ms_median": 200.0,
            "excel_only_ms_median": 150.0,
            "body_rows_median": 10.0,
            "body_cols_median": 5.0,
            "primary_response_bytes_median": 1024.0 * 1024.0,
        },
    )
    faster = mod.CaseResult(
        case_id="b",
        dataset="low_20k",
        scenario="rows_product",
        transport="binary_xpress",
        status="passed",
        duration_seconds=1.0,
        output_json="",
        stdout_log="",
        stderr_log="",
        metrics={
            "excel_total_ms_median": 125.0,
            "excel_only_ms_median": 100.0,
            "body_rows_median": 1.0,
            "body_cols_median": 1.0,
            "primary_response_bytes_median": 10.0,
        },
    )

    floors = mod.apply_floor_metrics([result, faster], total_floor_override=150.0)

    assert floors["excel_total_floor_ms"] == 150.0
    assert floors["excel_total_floor_source"] == "configured"
    assert floors["excel_only_floor_ms"] == 100.0
    assert result.metrics is not None
    assert result.metrics["visible_cells_median"] == 50.0
    assert result.metrics["excel_total_over_floor_ms"] == 50.0
    assert result.metrics["excel_total_over_floor_ms_per_response_mb"] == 50.0


def test_selected_uses_profile_defaults() -> None:
    args = Namespace(profile="smoke", datasets="", transports="", scenarios="")

    assert mod._selected(args, "datasets", mod.DATASETS) == ["smoke_5k"]


def test_visible_output_stress_scenarios_are_available() -> None:
    tall = mod.SCENARIOS["visible_tall_orders"]
    wide = mod.SCENARIOS["visible_wide_city"]

    assert tall.row_fields == ("order_id",)
    assert tall.column_fields == ()
    assert wide.row_fields == ("region",)
    assert wide.column_fields == ("city",)
