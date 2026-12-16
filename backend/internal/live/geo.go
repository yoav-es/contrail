package live

import "math"

// Spherical-earth geometry for the simulator. A sphere is accurate to about
// 0.5% against the WGS84 ellipsoid PostGIS uses, plenty for simulated
// traffic, and keeps every formula closed-form.

// EarthRadiusM is the mean earth radius (IUGG), in metres.
const EarthRadiusM = 6371008.8

const deg = math.Pi / 180

// vec3 is a point on the unit sphere.
type vec3 struct{ x, y, z float64 }

func toVec(lat, lon float64) vec3 {
	la, lo := lat*deg, lon*deg
	return vec3{math.Cos(la) * math.Cos(lo), math.Cos(la) * math.Sin(lo), math.Sin(la)}
}

func (v vec3) latLon() (lat, lon float64) {
	return math.Atan2(v.z, math.Hypot(v.x, v.y)) / deg, math.Atan2(v.y, v.x) / deg
}

// Distance is the great-circle distance in metres (haversine formula,
// stable for short distances).
func Distance(lat1, lon1, lat2, lon2 float64) float64 {
	dLat := (lat2 - lat1) * deg
	dLon := (lon2 - lon1) * deg
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*deg)*math.Cos(lat2*deg)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * EarthRadiusM * math.Asin(math.Min(1, math.Sqrt(a)))
}

// Bearing is the initial great-circle bearing from point 1 to point 2, in
// degrees clockwise from north, in [0, 360).
func Bearing(lat1, lon1, lat2, lon2 float64) float64 {
	φ1, φ2 := lat1*deg, lat2*deg
	dλ := (lon2 - lon1) * deg
	y := math.Sin(dλ) * math.Cos(φ2)
	x := math.Cos(φ1)*math.Sin(φ2) - math.Sin(φ1)*math.Cos(φ2)*math.Cos(dλ)
	return normDeg(math.Atan2(y, x) / deg)
}

// normDeg maps an angle to [0, 360).
func normDeg(d float64) float64 {
	d = math.Mod(d, 360)
	if d < 0 {
		d += 360
	}
	if d >= 360 { // math.Mod(-1e-15, 360)+360 rounds to 360
		d = 0
	}
	return d
}

// interpolate returns the point a fraction f of the way from a to b along
// the great circle (spherical linear interpolation). omega is the central
// angle between a and b in radians.
func interpolate(a, b vec3, omega, f float64) vec3 {
	if omega < 1e-12 {
		return a
	}
	s := math.Sin(omega)
	wa, wb := math.Sin((1-f)*omega)/s, math.Sin(f*omega)/s
	return vec3{wa*a.x + wb*b.x, wa*a.y + wb*b.y, wa*a.z + wb*b.z}
}
