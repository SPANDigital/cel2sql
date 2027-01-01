package opensearch

import (
	"regexp"

	"github.com/spandigital/cel2sql/v4/dialect/internal/identsafe"
)

var (
	// fieldNameRegexp validates OpenSearch SQL identifier format. Field names in
	// an index mapping may contain other characters, but cel2sql never quotes
	// identifiers, so only names that are valid bare identifiers are accepted.
	fieldNameRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	// reservedSQLKeywords is the OpenSearch list of the conformance suite's SPEC.md,
	// appendix "Reserved words" (163 words, suite v0.30.0): a field name or an
	// iteration variable on it is refused, matched ignoring case; any other word is
	// accepted. The text is copied from SPEC.md as it stands, and
	// conformance/reserved_words_test.go checks that it still equals the appendix.
	reservedSQLKeywords = identsafe.Words(`
all allow_leading_wildcard analyze_wildcard analyzer and as asc
auto_generate_synonyms_phrase_query between boolean boost by case case_insensitive cast
columns cross cutoff_frequency date_histogram day_hour day_microsecond day_minute
day_second default_field default_operator delete dense_rank desc describe distinct div
double else enable_position_increments end escape exclude exists extended_stats extract
false fields filter flags float from fuzziness fuzzy_max_expansions fuzzy_prefix_length
fuzzy_rewrite fuzzy_transpositions geo_bounding_box geo_cell geo_distance
geo_distance_range geo_intersects geo_polygon get_format group having highlight
histogram hour_microsecond hour_minute hour_second in in_terms include inner int integer
interval is join lenient like limit long low_freq_operator match match_bool_prefix
match_phrase match_phrase_prefix match_query matchphrase matchphrasequery matchquery
max_determinized_states max_expansions minimum_should_match minus minute_microsecond
minute_second missing multi_match multimatch multimatchquery natural not null nulls
offset on operator or order outer over partition percentile percentile_approx
percentiles phrase_slop position post_tags pre_tags prefix_length query query_string
quote_analyzer quote_field_suffix range rank regexp regexp_query reverse_nested rewrite
row_number score score_query scorequery second_microsecond select show
simple_query_string slop stats std stddev stddev_pop stddev_samp string tables term
terms then tie_breaker time_zone timestampadd timestampdiff tophits true union using
var_pop var_samp variance when where wildcard_query wildcardquery year_month
zero_terms_query
`)
)

// maxOpenSearchFieldNameLength is OpenSearch's limit on the name of a field
// of a mapping, counted for each segment of a path: the default of
// index.mapping.field_name_length.limit, 50,000 (conformance SPEC.md,
// "Limits", Column names).
const maxOpenSearchFieldNameLength = 50000

// validateLoopVariableName validates a loop variable's name as
// validateFieldName does, without the length limit: the limit is on a field
// of a mapping, and a loop variable is never one.
func validateLoopVariableName(name string) error {
	return identsafe.ValidateFieldName(name, "OpenSearch", 0, fieldNameRegexp, reservedSQLKeywords)
}

// validateFieldName validates that a field name is a bare OpenSearch SQL
// identifier of at most 50,000 characters.
func validateFieldName(name string) error {
	return identsafe.ValidateFieldName(name, "OpenSearch", maxOpenSearchFieldNameLength, fieldNameRegexp, reservedSQLKeywords)
}
