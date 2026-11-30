package execute

import (
	"strings"
	"testing"

	"piv/internal/datalimit"
)

func TestLoadRenderOptionsFromEnvDefaults(t *testing.T) {
	t.Setenv("PIV_NATIVE_BYTES_RESPONSE", "")
	t.Setenv("PIV_RAW_AXIS_XML", "")
	t.Setenv("PIV_ORDER_ALIGNED_LOOKUP", "")
	t.Setenv(datalimit.EnvVisibleRows, "")
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_SIZE", "")
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_MAX_BYTES", "")

	opts := loadRenderOptionsFromEnv(false)
	if !opts.NativeBytesResponse {
		t.Fatalf("expected default native-bytes response enabled")
	}
	if !opts.RawAxisXML {
		t.Fatalf("expected default raw-axis xml enabled")
	}
	if !opts.OrderAlignedLookup {
		t.Fatalf("expected default order-aligned lookup enabled")
	}
	if opts.VisibleRowLimit != datalimit.DefaultVisibleRows {
		t.Fatalf("unexpected default visible row limit: %d", opts.VisibleRowLimit)
	}
	if opts.Axis1FragmentCacheSize != defaultAxis1FragmentCacheSize {
		t.Fatalf("unexpected default axis1 cache size: %d", opts.Axis1FragmentCacheSize)
	}
	if opts.Axis1FragmentCacheMaxBytes != defaultAxis1FragmentCacheMaxBytes {
		t.Fatalf("unexpected default axis1 cache max-bytes: %d", opts.Axis1FragmentCacheMaxBytes)
	}
	if opts.Axis1FragmentCache != nil {
		t.Fatalf("expected no cache allocation when withCache=false")
	}
}

func TestLoadRenderOptionsFromEnvOverridesAndClamp(t *testing.T) {
	t.Setenv("PIV_NATIVE_BYTES_RESPONSE", "off")
	t.Setenv("PIV_RAW_AXIS_XML", "0")
	t.Setenv("PIV_ORDER_ALIGNED_LOOKUP", "false")
	t.Setenv(datalimit.EnvVisibleRows, "0")
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_SIZE", "-5")
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_MAX_BYTES", "-1")

	opts := loadRenderOptionsFromEnv(true)
	if opts.NativeBytesResponse {
		t.Fatalf("expected native-bytes response disabled")
	}
	if opts.RawAxisXML {
		t.Fatalf("expected raw-axis xml disabled")
	}
	if opts.OrderAlignedLookup {
		t.Fatalf("expected order-aligned lookup disabled")
	}
	if opts.VisibleRowLimit != 0 {
		t.Fatalf("expected visible row limit disabled, got %d", opts.VisibleRowLimit)
	}
	if opts.Axis1FragmentCacheSize != 0 {
		t.Fatalf("expected axis1 cache size clamp to 0, got %d", opts.Axis1FragmentCacheSize)
	}
	if opts.Axis1FragmentCacheMaxBytes != 0 {
		t.Fatalf("expected axis1 cache max-bytes clamp to 0, got %d", opts.Axis1FragmentCacheMaxBytes)
	}
	if opts.Axis1FragmentCache != nil {
		t.Fatalf("expected axis1 cache disabled when limits are zero")
	}
}

func TestLoadRenderOptionsFromEnvAllocatesCache(t *testing.T) {
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_SIZE", "3")
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_MAX_BYTES", "256")

	opts := loadRenderOptionsFromEnv(true)
	if opts.Axis1FragmentCache == nil {
		t.Fatalf("expected axis1 cache allocation")
	}
}

func TestAxis1FragmentCacheEviction(t *testing.T) {
	cache := newAxis1FragmentCache(2, 20)
	cache.Put("a", "12345")
	cache.Put("b", "67890")
	if cache.Len() != 2 {
		t.Fatalf("expected two entries, got %d", cache.Len())
	}
	if _, ok := cache.Get("a"); !ok {
		t.Fatalf("expected cache hit for key a")
	}
	cache.Put("c", "abcde")
	if cache.Len() != 2 {
		t.Fatalf("expected LRU eviction to keep two entries, got %d", cache.Len())
	}
	if _, ok := cache.Get("b"); ok {
		t.Fatalf("expected key b eviction after inserting c")
	}
	if _, ok := cache.Get("a"); !ok {
		t.Fatalf("expected key a to remain after recent access")
	}
	if _, ok := cache.Get("c"); !ok {
		t.Fatalf("expected key c cache hit")
	}
}

func TestShouldUseAxis1RawFragmentsRespectsEnvOptionsAndThreshold(t *testing.T) {
	layout := axisRenderLayout{
		Axis1Tuples: make([]axisRenderTuple, 5000),
	}
	for i := range layout.Axis1Tuples {
		layout.Axis1Tuples[i] = axisRenderTuple{
			Members: []axisRenderMember{{Hierarchy: "[D].[H]", UName: "[D].[H].&[" + stringifyValue(i) + "]"}},
		}
	}
	if !shouldUseAxis1RawFragments(layout, renderOptions{
		NativeBytesResponse: true,
		RawAxisXML:          true,
	}) {
		t.Fatalf("expected raw axis fragments enabled at threshold")
	}
	if shouldUseAxis1RawFragments(layout, renderOptions{
		NativeBytesResponse: false,
		RawAxisXML:          true,
	}) {
		t.Fatalf("expected native-bytes disabled to suppress raw axis fragments")
	}
	if shouldUseAxis1RawFragments(layout, renderOptions{
		NativeBytesResponse: true,
		RawAxisXML:          false,
	}) {
		t.Fatalf("expected raw-axis xml disabled to suppress raw axis fragments")
	}
}

func TestAppendAxis1FromLayoutUsesFragmentCache(t *testing.T) {
	layout := axisRenderLayout{
		Axis1Tuples: make([]axisRenderTuple, 5000),
	}
	for i := range layout.Axis1Tuples {
		layout.Axis1Tuples[i] = axisRenderTuple{
			Members: []axisRenderMember{
				{
					Hierarchy:   "[D].[H]",
					UName:       "[D].[H].&[" + stringifyValue(i) + "]",
					Caption:     stringifyValue(i),
					LName:       "[D].[H].[H]",
					LNum:        1,
					DisplayInfo: 0,
				},
			},
		}
	}

	opts := renderOptions{
		NativeBytesResponse: true,
		RawAxisXML:          true,
		Axis1FragmentCache:  newAxis1FragmentCache(2, 2*1024*1024),
	}
	var b1 strings.Builder
	appendAxis1FromLayout(&b1, layout, []string{"PARENT_UNIQUE_NAME"}, opts, dimensionPropsFragmentKey([]string{"PARENT_UNIQUE_NAME"}), map[memberFragmentCacheKey]memberFragment{})
	if opts.Axis1FragmentCache.Len() != 1 {
		t.Fatalf("expected cache fill after first axis build, len=%d", opts.Axis1FragmentCache.Len())
	}
	var b2 strings.Builder
	appendAxis1FromLayout(&b2, layout, []string{"PARENT_UNIQUE_NAME"}, opts, dimensionPropsFragmentKey([]string{"PARENT_UNIQUE_NAME"}), map[memberFragmentCacheKey]memberFragment{})
	if opts.Axis1FragmentCache.Len() != 1 {
		t.Fatalf("expected cache reuse without growth, len=%d", opts.Axis1FragmentCache.Len())
	}
	if b1.String() != b2.String() {
		t.Fatalf("expected cached axis fragment to match rebuilt output")
	}
}

func TestAppendMemberFromLayoutReusesCacheAcrossDisplayInfo(t *testing.T) {
	member := axisRenderMember{
		Hierarchy: "[D].[H]",
		UName:     "[D].[H].&[A]",
		Caption:   "A",
		LName:     "[D].[H].[H]",
		LNum:      1,
	}
	cache := map[memberFragmentCacheKey]memberFragment{}

	var b1 strings.Builder
	appendMemberFromLayout(&b1, member, []string{"PARENT_UNIQUE_NAME"}, dimensionPropsFragmentKey([]string{"PARENT_UNIQUE_NAME"}), cache)
	if len(cache) != 1 {
		t.Fatalf("expected one cached fragment after first write, got %d", len(cache))
	}

	member.DisplayInfo = 7
	var b2 strings.Builder
	appendMemberFromLayout(&b2, member, []string{"PARENT_UNIQUE_NAME"}, dimensionPropsFragmentKey([]string{"PARENT_UNIQUE_NAME"}), cache)
	if len(cache) != 1 {
		t.Fatalf("expected cache reuse across display info changes, got %d", len(cache))
	}
	if !strings.Contains(b1.String(), `<DisplayInfo>0</DisplayInfo>`) {
		t.Fatalf("expected first fragment to include original display info: %s", b1.String())
	}
	if !strings.Contains(b2.String(), `<DisplayInfo>7</DisplayInfo>`) {
		t.Fatalf("expected second fragment to include updated display info: %s", b2.String())
	}
	if strings.Contains(b2.String(), `<DisplayInfo>0</DisplayInfo>`) {
		t.Fatalf("expected second fragment to avoid stale cached display info: %s", b2.String())
	}
}
