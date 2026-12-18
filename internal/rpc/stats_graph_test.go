package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type captureStatsGraphCacheMetrics struct {
	NopMetrics
	hits       int
	misses     int
	stores     int
	storeError error
}

func (m *captureStatsGraphCacheMetrics) StatsGraphCacheLookup(hit bool) {
	if hit {
		m.hits++
		return
	}
	m.misses++
}

func (m *captureStatsGraphCacheMetrics) StatsGraphCacheStore(err error) {
	m.stores++
	m.storeError = err
}

func TestStatsGraphCacheEmitsLookupAndStoreMetrics(t *testing.T) {
	ctx := context.Background()
	cache := memory.NewStatsGraphCacheStore()
	metrics := &captureStatsGraphCacheMetrics{}
	router := &Router{
		deps:  Deps{Metrics: metrics, StatsGraphCache: cache},
		clock: clock.System,
	}
	claim := statsGraphTokenClaim{
		Kind: statsTokenKindBroadcast, ViewerUserID: 1, ChannelID: 2,
		Graph: "interactions", MinDate: 86400, MaxDate: 2 * 86400,
	}
	if _, ok := router.cachedStatsGraph(ctx, claim, 100); ok {
		t.Fatal("unexpected cache hit on empty cache")
	}
	graph := &tg.StatsGraph{JSON: tg.DataJSON{Data: `{"columns":[["x"]]}`}}
	router.storeStatsGraphCache(ctx, claim, graph, 100)
	if _, ok := router.cachedStatsGraph(ctx, claim, 100); !ok {
		t.Fatal("expected cache hit after store")
	}
	if metrics.hits != 1 || metrics.misses != 1 || metrics.stores != 1 || metrics.storeError != nil {
		t.Fatalf("cache metrics hits=%d misses=%d stores=%d err=%v, want 1/1/1/nil",
			metrics.hits, metrics.misses, metrics.stores, metrics.storeError)
	}
}

func TestStatsGraphJSONGoldenShapes(t *testing.T) {
	x := []any{"x", int64(1000), int64(2000)}
	series := []statsGraphValueSeries{
		{Key: "a", Label: "A", Values: []int{1, 2}},
		{Key: "b", Label: "B", Values: []int{3, 4}},
	}
	cases := []struct {
		name  string
		shape statsGraphShape
		dark  bool
		want  string
	}{
		{
			name: "line light", shape: statsGraphShapeLine,
			want: `{"columns":[["x",1000,2000],["y0",1,2],["y1",3,4]],"types":{"x":"x","y0":"line","y1":"line"},"names":{"y0":"A","y1":"B"},"colors":{"y0":"#4A90E2","y1":"#50E3C2"}}`,
		},
		{
			name: "line dark", shape: statsGraphShapeLine, dark: true,
			want: `{"columns":[["x",1000,2000],["y0",1,2],["y1",3,4]],"types":{"x":"x","y0":"line","y1":"line"},"names":{"y0":"A","y1":"B"},"colors":{"y0":"#5CA5F2","y1":"#4FD1C5"}}`,
		},
		{
			name: "bar", shape: statsGraphShapeBar,
			want: `{"columns":[["x",1000,2000],["y0",1,2],["y1",3,4]],"types":{"x":"x","y0":"bar","y1":"bar"},"names":{"y0":"A","y1":"B"},"colors":{"y0":"#4A90E2","y1":"#50E3C2"}}`,
		},
		{
			name: "stacked bar", shape: statsGraphShapeStackedBar,
			want: `{"columns":[["x",1000,2000],["y0",1,2],["y1",3,4]],"types":{"x":"x","y0":"bar","y1":"bar"},"names":{"y0":"A","y1":"B"},"colors":{"y0":"#4A90E2","y1":"#50E3C2"},"stacked":true}`,
		},
		{
			name: "pie percentage area", shape: statsGraphShapePie,
			want: `{"columns":[["x",1000,2000],["y0",1,2],["y1",3,4]],"types":{"x":"x","y0":"area","y1":"area"},"names":{"y0":"A","y1":"B"},"colors":{"y0":"#4A90E2","y1":"#50E3C2"},"percentage":true}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(buildStatsGraphJSON(tc.shape, tc.dark, x, series))
			if err != nil {
				t.Fatalf("marshal graph: %v", err)
			}
			if got := string(data); got != tc.want {
				t.Fatalf("graph JSON = %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestStatsMuteGraphRespectsHistoryCoverage(t *testing.T) {
	router := &Router{}
	claim := statsGraphTokenClaim{}.withGraph("mute")
	days := []domain.ChannelStatsDay{{Date: 86400, Members: 3, MutedMembers: 2}}
	if _, ok := router.broadcastGraph(claim, domain.ChannelStats{MuteHistoryComplete: false, Days: days}).(*tg.StatsGraphError); !ok {
		t.Fatalf("incomplete mute history graph = %T, want *tg.StatsGraphError", router.broadcastGraph(claim, domain.ChannelStats{Days: days}))
	}
	graph, ok := router.broadcastGraph(claim, domain.ChannelStats{MuteHistoryComplete: true, Days: days}).(*tg.StatsGraph)
	if !ok {
		t.Fatalf("complete mute history graph = %T, want *tg.StatsGraph", router.broadcastGraph(claim, domain.ChannelStats{MuteHistoryComplete: true, Days: days}))
	}
	var payload struct {
		Columns [][]any           `json:"columns"`
		Types   map[string]string `json:"types"`
		Names   map[string]string `json:"names"`
	}
	if err := json.Unmarshal([]byte(graph.JSON.Data), &payload); err != nil {
		t.Fatalf("decode mute graph: %v", err)
	}
	if payload.Types["y0"] != "line" || payload.Names["y0"] != "Muted" || len(payload.Columns) != 2 || payload.Columns[1][1] != float64(2) {
		t.Fatalf("mute graph payload = %+v", payload)
	}
}

func TestStatsGraphDarkPaletteDiffersFromLight(t *testing.T) {
	light := statsGraphPalette(false)
	dark := statsGraphPalette(true)
	if len(light) != len(dark) || len(light) == 0 {
		t.Fatalf("palette lengths light=%d dark=%d", len(light), len(dark))
	}
	for i := range light {
		if light[i] == dark[i] {
			t.Fatalf("dark palette entry %d matches light: %s", i, dark[i])
		}
	}
	if statsGraphColors[0] != "#4A90E2" {
		t.Fatalf("light palette first color changed: %s", statsGraphColors[0])
	}
}

func TestStatsEmotionGraphSeriesAreDeterministic(t *testing.T) {
	router := &Router{}
	days := []domain.ChannelStatsDay{{
		Date: 86400,
		ByReaction: []domain.StatsReactionCount{
			{Reaction: domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "👍"}, Count: 2},
			{Reaction: domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "👎"}, Count: 1},
			{Reaction: domain.MessageReaction{Type: domain.MessageReactionCustomEmoji, DocumentID: 5}, Count: 3},
		},
		Reactions: 6,
	}}
	graph, ok := router.statsReactionEmotionGraph(statsGraphTokenClaim{}, days).(*tg.StatsGraph)
	if !ok {
		t.Fatalf("emotion graph = %T, want *tg.StatsGraph", graph)
	}
	var payload struct {
		Columns [][]any           `json:"columns"`
		Types   map[string]string `json:"types"`
		Names   map[string]string `json:"names"`
		Colors  map[string]string `json:"colors"`
		Stacked bool              `json:"stacked"`
	}
	if err := json.Unmarshal([]byte(graph.JSON.Data), &payload); err != nil {
		t.Fatalf("decode emotion graph: %v", err)
	}
	if !payload.Stacked || payload.Types["y0"] != "bar" || payload.Types["y1"] != "bar" || payload.Types["y2"] != "bar" {
		t.Fatalf("emotion graph shape = %+v", payload)
	}
	if payload.Names["y0"] != "Positive" || payload.Names["y1"] != "Negative" || payload.Names["y2"] != "Other" {
		t.Fatalf("emotion graph names = %+v", payload.Names)
	}
	if len(payload.Columns) != 4 || payload.Columns[0][1] != float64(86400*1000) {
		t.Fatalf("emotion graph columns = %+v", payload.Columns)
	}
	want := []float64{2, 1, 3}
	for i := range want {
		if got := payload.Columns[i+1][1]; got != want[i] {
			t.Fatalf("emotion column %d = %v, want %v", i, got, want[i])
		}
	}
	if payload.Colors["y0"] != "#4A90E2" || payload.Colors["y1"] != "#50E3C2" || payload.Colors["y2"] != "#F5A623" {
		t.Fatalf("emotion colors = %+v", payload.Colors)
	}
}
