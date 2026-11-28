CREATE FUNCTION cmp_inventory_search_trigrams(text) RETURNS text[]
    LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT AS $$
        SELECT ARRAY(SELECT substr($1,position,3) FROM generate_series(1,char_length($1)-2) AS position)
$$;

CREATE FUNCTION cmp_inventory_instance_search_terms(text,text,jsonb,text) RETURNS text[]
    LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT AS $$
        SELECT cmp_inventory_search_trigrams(lower($1)||chr(1)||lower($2)||chr(1)||$3::text||chr(1)||lower($4))
$$;
