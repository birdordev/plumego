-- Pre-bind the helper function so the index can still be built and rebuilt while PostgreSQL restricts search_path.
CREATE OR REPLACE FUNCTION cmp_inventory_instance_search_terms(text, text, jsonb, text) RETURNS text[]
    LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT
    RETURN cmp_inventory_search_trigrams(lower($1)||chr(1)||lower($2)||chr(1)||$3::text||chr(1)||lower($4));
