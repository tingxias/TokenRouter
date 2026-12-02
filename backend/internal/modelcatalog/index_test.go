package modelcatalog

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Indexed pages include bare and qualified aliases, so match counts can exceed
// the selected page size. Mutating a returned page and name list verifies that
// later searches retain their prepared attributes, providers, and lookup
// names.

// TestIndexQueriesCopyOnlyReturnedValues filters alias rows and mutates the
// selected page's values and schedule. Later queries must retain prepared names,
// providers, and price periods, while out-of-range offsets return no items.
func TestIndexQueriesCopyOnlyReturnedValues(t *testing.T) {
	catalog, err := Parse([]byte(`{"providers":{"openai":{"models":{"one":{"name":"First","reasoning":true},"two":{"name":"Second","reasoning":false}}}}}`))
	require.NoError(t, err)
	for key, entry := range catalog.Entries {
		entry.TimePricing = &DailyPricingSchedule{
			Timezone:     "UTC",
			WeekdaysOnly: true,
			Periods:      []DailyPricingPeriod{{StartTime: "09:00", EndTime: "10:00", Multiplier: 2}},
		}
		catalog.Entries[key] = entry
	}
	index := NewIndex(catalog)
	page := index.Search(AttributeQuery{Search: "first", Capability: "reasoning", Limit: 1})
	require.Equal(t, 2, page.Total)
	require.Len(t, page.Items, 1)
	*page.Items[0].Attributes.DisplayName = "changed"
	page.Items[0].TimePricing.Periods[0].StartTime = "11:00"
	page.Providers[0] = "changed"
	names := index.ModelIDs()
	names[0] = "changed"
	next := index.Search(AttributeQuery{Search: "first", Capability: "reasoning", Limit: 1})
	require.Equal(t, "First", *next.Items[0].Attributes.DisplayName)
	require.Equal(t, "09:00", next.Items[0].TimePricing.Periods[0].StartTime)
	require.Equal(t, []string{"openai"}, next.Providers)
	require.NotContains(t, index.ModelIDs(), "changed")
	require.Empty(t, index.Search(AttributeQuery{Offset: 100, Limit: 1}).Items)
}

// BenchmarkIndexPage measures repeated twenty-row queries against a parsed
// offline publication. Every iteration must return the requested page size,
// while catalog loading and index construction remain outside the timer.
func BenchmarkIndexPage(b *testing.B) {
	body, err := Offline()
	require.NoError(b, err)
	catalog, err := Parse(body)
	require.NoError(b, err)
	index := NewIndex(catalog)
	b.ResetTimer()
	for range b.N {
		page := index.Search(AttributeQuery{Limit: 20})
		if len(page.Items) != 20 {
			b.Fatal("missing page")
		}
	}
}
