package columns

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func compileLayout(t *testing.T, body string) *Set {
	t.Helper()

	set, err := Compile([]byte(body))
	require.NoError(t, err)

	return set
}

func TestEvaluateFacetsOnlyRunsFacetedColumns(t *testing.T) {
	set := compileLayout(t, `{"name":"t","columns":[
		{"id":"level","name":"Level","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.level })"},
		{"id":"path","name":"Path","handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.path })"}
	]}`)

	require.True(t, set.HasFaceted())

	facets, err := set.EvaluateFacets(models.Message{
		Content:     `{"level":"error","path":"/api"}`,
		JsonContent: []byte(`{"level":"error","path":"/api"}`),
		IsJson:      true,
	})
	require.NoError(t, err)

	require.Len(t, facets, 1, "only the faceted column contributes")
	assert.Equal(t, models.Facet{Name: "Level", Value: "error"}, facets[0])
}

func TestEvaluateFacetsKeepsExplicitFacets(t *testing.T) {
	set := compileLayout(t, `{"name":"t","columns":[
		{"id":"level","name":"Level","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.level, facets: [{ name: 'Severity', value: line.json_content.level === 'error' ? 'high' : 'low' }] })"}
	]}`)

	facets, err := set.EvaluateFacets(models.Message{
		Content:     `{"level":"error"}`,
		JsonContent: []byte(`{"level":"error"}`),
		IsJson:      true,
	})
	require.NoError(t, err)

	assert.Contains(t, facets, models.Facet{Name: "Severity", Value: "high"})
	assert.Contains(t, facets, models.Facet{Name: "Level", Value: "error"})
}

func TestEvaluateFacetsSkipsThrowingHandlers(t *testing.T) {
	set := compileLayout(t, `{"name":"t","columns":[
		{"id":"boom","name":"Boom","faceted":true,"handlerTsCode":"(line: Message): CellHandler => { throw new Error('nope') }"},
		{"id":"level","name":"Level","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.level })"}
	]}`)

	facets, err := set.EvaluateFacets(models.Message{
		Content:     `{"level":"info"}`,
		JsonContent: []byte(`{"level":"info"}`),
		IsJson:      true,
	})
	require.NoError(t, err)

	assert.Equal(t, []models.Facet{{Name: "Level", Value: "info"}}, facets)
}

func TestHasFacetedIsFalseWithoutFacetedColumns(t *testing.T) {
	set := compileLayout(t, `{"name":"t","columns":[
		{"id":"path","name":"Path","handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.path })"}
	]}`)

	assert.False(t, set.HasFaceted())

	facets, err := set.EvaluateFacets(models.Message{Content: "{}", JsonContent: []byte("{}"), IsJson: true})
	require.NoError(t, err)
	assert.Empty(t, facets)
}

func TestEpochChangesPerCompilation(t *testing.T) {
	document := `{"name":"t","columns":[{"id":"l","name":"L","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: 'x' })"}]}`

	first := compileLayout(t, document)
	second := compileLayout(t, document)

	assert.NotZero(t, first.Epoch())
	assert.NotEqual(t, first.Epoch(), second.Epoch(), "a recompiled layout invalidates cached facets")
}
