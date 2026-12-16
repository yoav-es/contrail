-- Reference lists for filters.

-- name: ListCountriesWithAirports :many
-- Countries that have at least one airport, by name (code breaks ties).
SELECT c.code, c.name, c.continent
FROM countries c
WHERE EXISTS (SELECT 1 FROM airports a WHERE a.country_code = c.code)
ORDER BY c.name, c.code;
