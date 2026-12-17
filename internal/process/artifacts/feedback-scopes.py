"""Shared consolidation/guidance chain, design #43322 §16.3.

Compose after feedback-common.py: normalise and canonical_state are shared
with ingest. Reference area IDs are seed-authored ASCII identifiers.
"""
import math


EARTH_RADIUS_KM = 6371.0088


def great_circle_km(latitude, longitude, centre_latitude, centre_longitude):
    lat1, lat2 = math.radians(latitude), math.radians(centre_latitude)
    dlat = lat2 - lat1
    dlon = math.radians(centre_longitude - longitude)
    a = math.sin(dlat / 2) ** 2 + math.cos(lat1) * math.cos(lat2) * math.sin(dlon / 2) ** 2
    return 2 * EARTH_RADIUS_KM * math.asin(math.sqrt(min(1.0, max(0.0, a))))


def nearest_area(job, reference):
    latitude, longitude = job.get('latitude'), job.get('longitude')
    if latitude is None or longitude is None:
        return None
    if not (math.isfinite(latitude) and math.isfinite(longitude) and -90 <= latitude <= 90 and -180 <= longitude <= 180):
        raise ValueError('invalid job coordinates')
    candidates = []
    for area in reference.get('areas', []):
        distance = great_circle_km(latitude, longitude, area['latitude'], area['longitude'])
        if distance <= area['radiusKm']:
            candidates.append((distance, area['id']))
    return min(candidates)[1] if candidates else None


def scope_chain(customer_id, job, reference):
    """Return the fixed finest-first identity keys; missing levels are omitted."""
    customer = 'Insight Customer ' + str(customer_id)
    category, expertise = job.get('mgoCategory'), job.get('expertise')
    if category is None or category == -1:
        return [customer]
    country = normalise(job.get('country') or '')
    state = canonical_state(job.get('state') or '', reference)
    city = normalise(job.get('city') or '')
    area = nearest_area(job, reference)
    places = []
    if country and state and city:
        places.append('City ' + country + ' / ' + state + ' / ' + city)
    if area is not None:
        places.append('Area ' + area)
    if country and state:
        places.append('Region ' + country + ' / ' + state)
    profile = customer + ' | Job category ' + str(category)
    profiles = []
    if expertise is not None and expertise != 0:
        profiles.append(profile + ' | Expertise ' + str(expertise))
    profiles.append(profile)
    result = []
    for prefix in profiles:
        result.extend(prefix + ' | ' + place for place in places)
        result.append(prefix)
    return result + [customer]
