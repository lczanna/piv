"""
Tests for model auto-inference.

Run: pytest tests/test_model_builder.py -v
"""
import duckdb
import pytest
from piv_cli.infer.model_builder import ModelBuilder


@pytest.fixture
def conn_with_sales():
    """DuckDB connection with a typical sales table."""
    conn = duckdb.connect(":memory:")
    conn.execute("""
        CREATE TABLE sales_fact AS SELECT * FROM (VALUES
            ('Electronics', 'Phones', 'iPhone', 'US', 'West', 'SF', 999.0, 'ORD-1', 5, DATE '2024-01-15'),
            ('Electronics', 'Laptops', 'MacBook', 'US', 'East', 'NYC', 2499.0, 'ORD-2', 2, DATE '2024-02-20'),
            ('Clothing', 'Outerwear', 'Jacket', 'JP', 'Kanto', 'Tokyo', 249.0, 'ORD-3', 10, DATE '2024-03-10'),
            ('Clothing', 'Footwear', 'Shoes', 'JP', 'Kansai', 'Osaka', 159.0, 'ORD-4', 8, DATE '2024-04-05'),
            ('Home', 'Kitchen', 'Blender', 'US', 'West', 'Portland', 89.0, 'ORD-5', 15, DATE '2024-05-22')
        ) AS t(product_category, product_subcategory, product_name, country, region, city,
               revenue, order_id, quantity, order_date)
    """)
    return conn


@pytest.fixture
def conn_minimal():
    """DuckDB connection with a minimal table (no obvious patterns)."""
    conn = duckdb.connect(":memory:")
    conn.execute("""
        CREATE TABLE data AS SELECT * FROM (VALUES
            ('A', 1.5, 100),
            ('B', 2.3, 200),
            ('C', 0.8, 150)
        ) AS t(label, score, value)
    """)
    return conn


class TestModelInference:
    def test_build_flat_uses_single_dimension_with_all_columns(self, conn_with_sales):
        builder = ModelBuilder(conn_with_sales)
        config = builder.build_flat("sales_fact")
        cube = config.cubes[0]

        assert len(cube.dimensions) == 1
        dim = cube.dimensions[0]
        assert dim.name == "Sales"
        assert [l.name for l in dim.hierarchy] == [
            "product_category",
            "product_subcategory",
            "product_name",
            "country",
            "region",
            "city",
            "revenue",
            "order_id",
            "quantity",
            "order_date",
        ]

        assert len(cube.measures) == 1
        assert cube.measures[0].name == "Row Count"
        assert cube.measures[0].aggregation == "count"

    def test_detects_measures(self, conn_with_sales):
        builder = ModelBuilder(conn_with_sales)
        config = builder.build("sales_fact")
        cube = config.cubes[0]

        measure_names = [m.name for m in cube.measures]
        assert "Revenue" in measure_names
        assert "Quantity" in measure_names

    def test_detects_dimensions(self, conn_with_sales):
        builder = ModelBuilder(conn_with_sales)
        config = builder.build("sales_fact")
        cube = config.cubes[0]

        dim_names = [d.name for d in cube.dimensions]
        # Should detect geography and product hierarchies
        assert any("Geo" in d or "Country" in d for d in dim_names) or \
               any("country" in l.column for d in cube.dimensions for l in d.hierarchy)

    def test_detects_time_dimension(self, conn_with_sales):
        builder = ModelBuilder(conn_with_sales)
        config = builder.build("sales_fact")
        cube = config.cubes[0]

        time_dims = [d for d in cube.dimensions if d.type == "time"]
        assert len(time_dims) >= 1
        # Time dimension should have Year, Quarter, Month levels
        levels = [l.name for l in time_dims[0].hierarchy]
        assert "Year" in levels
        assert "Month" in levels

    def test_skips_id_columns(self, conn_with_sales):
        builder = ModelBuilder(conn_with_sales)
        config = builder.build("sales_fact")
        cube = config.cubes[0]

        all_columns = set()
        for m in cube.measures:
            all_columns.add(m.column)
        for d in cube.dimensions:
            for l in d.hierarchy:
                all_columns.add(l.column)
        
        assert "order_id" not in all_columns

    def test_fallback_row_count(self, conn_minimal):
        """If no obvious measures, should add Row Count."""
        builder = ModelBuilder(conn_minimal)
        config = builder.build("data")
        cube = config.cubes[0]

        # Should have at least one measure
        assert len(cube.measures) >= 1

    def test_cube_name_from_table(self, conn_with_sales):
        builder = ModelBuilder(conn_with_sales)
        config = builder.build("sales_fact")
        assert config.cubes[0].name == "Sales"

    def test_hierarchy_detection(self, conn_with_sales):
        """Should detect country → region → city as a hierarchy."""
        builder = ModelBuilder(conn_with_sales)
        config = builder.build("sales_fact")
        cube = config.cubes[0]

        # Find a dimension with multiple levels containing geo columns
        multi_level_dims = [d for d in cube.dimensions if len(d.hierarchy) > 1]
        geo_cols = {"country", "region", "city"}
        
        found_geo = False
        for dim in multi_level_dims:
            dim_cols = {l.column for l in dim.hierarchy}
            if dim_cols & geo_cols:
                found_geo = True
                break
        
        assert found_geo, f"Expected geo hierarchy, got dims: {[(d.name, [l.column for l in d.hierarchy]) for d in cube.dimensions]}"
