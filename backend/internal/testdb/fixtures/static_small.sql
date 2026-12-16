-- Small, hand-made static dataset for tests (API, tester, web mocks).
-- Real airport coordinates; ids are fixture-only. Keep it small and stable:
-- tests assert on these exact rows. Document changes in the module docs.
--
-- Cases covered:
--   * airport without IATA (LLHZ), several large hubs, one medium (ETM)
--   * two airports in one city (LHR, LGW)
--   * inactive airline with no routes (id 5), airline without country (id 6)
--   * codeshare route, one-stop route, return routes, a route only one way
--   * ETM -> JFK has no direct route but connects via TLV (for M4)

INSERT INTO countries (code, name, continent) VALUES
    ('AE', 'United Arab Emirates', 'AS'),
    ('DE', 'Germany',              'EU'),
    ('FR', 'France',               'EU'),
    ('GB', 'United Kingdom',       'EU'),
    ('IL', 'Israel',               'AS'),
    ('TR', 'Turkey',               'AS'),
    ('US', 'United States',        'NA');

INSERT INTO airports (id, ident, iata, icao, name, type, municipality, country_code, region_code, elevation_ft, scheduled_service, location)
SELECT id, ident, iata, icao, name, type, municipality, country_code, region_code, elevation_ft, scheduled_service,
       ST_SetSRID(ST_MakePoint(lon, lat), 4326)::geography          -- note: lon first
FROM (VALUES
    (1,  'LLBG', 'TLV', 'LLBG', 'Ben Gurion International Airport',   'large_airport',  'Tel Aviv',  'IL', 'IL-M',  135, true,  32.0114,  34.8867),
    (2,  'LLER', 'ETM', 'LLER', 'Ramon International Airport',        'medium_airport', 'Eilat',     'IL', 'IL-D',  288, true,  29.7237,  35.0114),
    (3,  'LLHZ', NULL,  'LLHZ', 'Herzliya Airport',                   'small_airport',  'Herzliya',  'IL', 'IL-TA', 120, false, 32.1806,  34.8347),
    (4,  'EGLL', 'LHR', 'EGLL', 'London Heathrow Airport',            'large_airport',  'London',    'GB', 'GB-ENG', 83, true,  51.4706,  -0.461941),
    (5,  'EGKK', 'LGW', 'EGKK', 'London Gatwick Airport',             'large_airport',  'London',    'GB', 'GB-ENG',202, true,  51.1481,  -0.190278),
    (6,  'LFPG', 'CDG', 'LFPG', 'Charles de Gaulle International Airport', 'large_airport', 'Paris', 'FR', 'FR-IDF',392, true,  49.0128,   2.55),
    (7,  'EDDF', 'FRA', 'EDDF', 'Frankfurt am Main Airport',          'large_airport',  'Frankfurt', 'DE', 'DE-HE', 364, true,  50.0333,   8.57056),
    (8,  'KJFK', 'JFK', 'KJFK', 'John F Kennedy International Airport','large_airport', 'New York',  'US', 'US-NY',  13, true,  40.6398, -73.7789),
    (9,  'OMDB', 'DXB', 'OMDB', 'Dubai International Airport',        'large_airport',  'Dubai',     'AE', 'AE-DU',  62, true,  25.2528,  55.3644),
    (10, 'LTFM', 'IST', 'LTFM', 'Istanbul Airport',                   'large_airport',  'Istanbul',  'TR', 'TR-34', 325, true,  41.2753,  28.7519)
) AS a(id, ident, iata, icao, name, type, municipality, country_code, region_code, elevation_ft, scheduled_service, lat, lon);

INSERT INTO airlines (id, name, alias, iata, icao, callsign, country_code, active) VALUES
    (1, 'El Al Israel Airlines',          NULL, 'LY', 'ELY', 'ELAL',      'IL', true),
    (2, 'British Airways',                NULL, 'BA', 'BAW', 'SPEEDBIRD', 'GB', true),
    (3, 'Lufthansa',                      NULL, 'LH', 'DLH', 'LUFTHANSA', 'DE', true),
    (4, 'Emirates',                       NULL, 'EK', 'UAE', 'EMIRATES',  'AE', true),
    (5, 'Sun d''Or International Airlines', NULL, '7L', 'ERO', 'ORTAL',   'IL', false),
    (6, 'Unknown Charter',                NULL, NULL, NULL,  NULL,        NULL, true);

INSERT INTO aircraft_types (name, iata, icao) VALUES
    ('Airbus A320',          '320', 'A320'),
    ('Airbus A380-800',      '388', 'A388'),
    ('Boeing 737-800',       '738', 'B738'),
    ('Boeing 777-300ER',     '77W', 'B77W'),
    ('Boeing 787-9',         '789', 'B789');

-- distance_km is computed exactly the way the importer must compute it.
INSERT INTO routes (airline_id, src_airport_id, dst_airport_id, codeshare, stops, equipment, distance_km)
SELECT r.airline_id, s.id, d.id, r.codeshare, r.stops, r.equipment,
       ST_Distance(s.location, d.location) / 1000.0
FROM (VALUES
    -- El Al
    (1, 'TLV', 'LHR', false, 0, '{789}'::text[]),
    (1, 'LHR', 'TLV', false, 0, '{789}'),
    (1, 'TLV', 'JFK', false, 0, '{789,77W}'),
    (1, 'JFK', 'TLV', false, 0, '{789,77W}'),
    (1, 'TLV', 'CDG', false, 0, '{738}'),
    (1, 'CDG', 'TLV', false, 0, '{738}'),
    (1, 'TLV', 'ETM', false, 0, '{738}'),
    (1, 'ETM', 'TLV', false, 0, '{738}'),
    (1, 'TLV', 'FRA', true,  0, '{320}'),     -- codeshare (operated by LH)
    (1, 'TLV', 'IST', false, 0, '{738}'),     -- one way only
    -- British Airways
    (2, 'LHR', 'TLV', false, 0, '{320}'),
    (2, 'TLV', 'LHR', false, 0, '{320}'),
    (2, 'LHR', 'JFK', false, 0, '{77W,388}'),
    (2, 'JFK', 'LHR', false, 0, '{77W,388}'),
    (2, 'LHR', 'DXB', false, 0, '{388}'),
    (2, 'LHR', 'CDG', false, 0, '{320}'),
    (2, 'LGW', 'TLV', false, 0, '{320}'),
    -- Lufthansa
    (3, 'FRA', 'TLV', false, 0, '{320}'),
    (3, 'TLV', 'FRA', false, 0, '{320}'),
    (3, 'FRA', 'JFK', false, 0, '{388}'),
    (3, 'FRA', 'LHR', false, 0, '{320}'),
    (3, 'FRA', 'IST', false, 0, '{320}'),
    (3, 'IST', 'JFK', false, 1, '{789}'),     -- one stop
    -- Emirates
    (4, 'DXB', 'TLV', false, 0, '{77W}'),
    (4, 'TLV', 'DXB', false, 0, '{77W}'),
    (4, 'DXB', 'LHR', false, 0, '{388}'),
    (4, 'DXB', 'JFK', false, 0, '{388}'),
    -- Unknown Charter
    (6, 'TLV', 'ETM', false, 0, '{}')
) AS r(airline_id, src, dst, codeshare, stops, equipment)
JOIN airports s ON s.iata = r.src
JOIN airports d ON d.iata = r.dst;
