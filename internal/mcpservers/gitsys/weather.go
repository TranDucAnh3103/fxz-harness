package gitsys

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
)

// WeatherForecast represents compact Vietnamese-friendly weather telemetry for one location.
type WeatherForecast struct {
	Location          string  `json:"location"`
	Date              string  `json:"date"`
	CurrentTempC      float64 `json:"current_temp_c"`
	CurrentCondition  string  `json:"current_condition"`
	WindKmh           float64 `json:"wind_kmh"`
	TodayMinC         float64 `json:"today_min_c"`
	TodayMaxC         float64 `json:"today_max_c"`
	TodayCondition    string  `json:"today_condition"`
	RainChancePct     int     `json:"rain_chance_pct"`
	PrecipitationMm   float64 `json:"precipitation_mm"`
	UVIndexMax        float64 `json:"uv_index_max"`
	TomorrowMinC      float64 `json:"tomorrow_min_c,omitempty"`
	TomorrowMaxC      float64 `json:"tomorrow_max_c,omitempty"`
	TomorrowCondition string  `json:"tomorrow_condition,omitempty"`
	TomorrowRainPct   int     `json:"tomorrow_rain_pct,omitempty"`
}

// WeatherReport wraps forecasts for one or more locations.
type WeatherReport struct {
	Timezone  string            `json:"timezone"`
	CheckedAt string            `json:"checked_at"`
	Locations []WeatherForecast `json:"locations"`
	Errors    map[string]string `json:"errors,omitempty"`
}

type geoPreset struct {
	Label string
	Lat   float64
	Lon   float64
}

var defaultWeatherPresets = []geoPreset{
	{Label: "Thủ Đức, TP.HCM", Lat: 10.8491, Lon: 106.7537},
	{Label: "Quận 1, TP.HCM", Lat: 10.7756, Lon: 106.7004},
}

// WeatherClient queries Open-Meteo (free, no API key required).
type WeatherClient struct {
	forecastBaseURL string
	geocodeBaseURL  string
	httpClient      *http.Client
	loc             *time.Location
}

// NewWeatherClient creates a low-memory Open-Meteo client defaulting to Asia/Ho_Chi_Minh.
func NewWeatherClient(httpClient *http.Client) *WeatherClient {
	if httpClient == nil {
		httpClient = httputil.NewLowMemClient(12 * time.Second)
	}
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	return &WeatherClient{
		forecastBaseURL: "https://api.open-meteo.com/v1/forecast",
		geocodeBaseURL:  "https://geocoding-api.open-meteo.com/v1/search",
		httpClient:      httpClient,
		loc:             loc,
	}
}

// FetchWeather retrieves today's & tomorrow's forecast for the requested locations (defaults to Thủ Đức & Quận 1).
func (w *WeatherClient) FetchWeather(ctx context.Context, locations []string) (WeatherReport, error) {
	targets := resolvePresets(locations)
	rep := WeatherReport{
		Timezone:  "Asia/Ho_Chi_Minh",
		CheckedAt: time.Now().In(w.loc).Format("2006-01-02 15:04"),
		Locations: make([]WeatherForecast, 0, len(targets)),
	}
	errs := make(map[string]string)

	for _, t := range targets {
		lat, lon, label := t.Lat, t.Lon, t.Label
		if lat == 0 && lon == 0 {
			gLat, gLon, gLabel, err := w.geocode(ctx, label)
			if err != nil {
				errs[label] = err.Error()
				continue
			}
			lat, lon, label = gLat, gLon, gLabel
		}
		fc, err := w.fetchForecast(ctx, label, lat, lon)
		if err != nil {
			errs[label] = err.Error()
			continue
		}
		rep.Locations = append(rep.Locations, fc)
	}
	if len(errs) > 0 {
		rep.Errors = errs
	}
	if len(rep.Locations) == 0 && len(errs) > 0 {
		return rep, fmt.Errorf("failed to fetch weather for all requested locations")
	}
	return rep, nil
}

func resolvePresets(locations []string) []geoPreset {
	if len(locations) == 0 {
		return defaultWeatherPresets
	}
	out := make([]geoPreset, 0, len(locations))
	for _, raw := range locations {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		switch {
		case strings.Contains(lower, "thủ đức") || strings.Contains(lower, "thu duc"):
			out = append(out, defaultWeatherPresets[0])
		case strings.Contains(lower, "quận 1") || strings.Contains(lower, "quan 1") || lower == "q1":
			out = append(out, defaultWeatherPresets[1])
		case lower == "hồ chí minh" || lower == "ho chi minh" || lower == "tp.hcm" || lower == "tphcm" || lower == "hcm":
			out = append(out, defaultWeatherPresets...)
		default:
			out = append(out, geoPreset{Label: trimmed})
		}
	}
	if len(out) == 0 {
		return defaultWeatherPresets
	}
	return out
}

func (w *WeatherClient) geocode(ctx context.Context, name string) (float64, float64, string, error) {
	u, err := url.Parse(w.geocodeBaseURL)
	if err != nil {
		return 0, 0, "", err
	}
	q := u.Query()
	q.Set("name", name)
	q.Set("count", "1")
	q.Set("language", "vi")
	q.Set("format", "json")
	u.RawQuery = q.Encode()

	body, err := w.doGet(ctx, u.String())
	if err != nil {
		return 0, 0, "", err
	}
	var res struct {
		Results []struct {
			Name      string  `json:"name"`
			Admin1    string  `json:"admin1"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return 0, 0, "", fmt.Errorf("decode geocode: %w", err)
	}
	if len(res.Results) == 0 {
		return 0, 0, "", fmt.Errorf("location not found: %s", name)
	}
	r := res.Results[0]
	label := r.Name
	if r.Admin1 != "" && !strings.EqualFold(r.Name, r.Admin1) {
		label = r.Name + ", " + r.Admin1
	}
	return r.Latitude, r.Longitude, label, nil
}

func (w *WeatherClient) fetchForecast(ctx context.Context, label string, lat, lon float64) (WeatherForecast, error) {
	u, err := url.Parse(w.forecastBaseURL)
	if err != nil {
		return WeatherForecast{}, err
	}
	q := u.Query()
	q.Set("latitude", fmt.Sprintf("%.4f", lat))
	q.Set("longitude", fmt.Sprintf("%.4f", lon))
	q.Set("current", "temperature_2m,weather_code,wind_speed_10m")
	q.Set("daily", "weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max,precipitation_sum,uv_index_max")
	q.Set("timezone", "Asia/Ho_Chi_Minh")
	q.Set("forecast_days", "2")
	u.RawQuery = q.Encode()

	body, err := w.doGet(ctx, u.String())
	if err != nil {
		return WeatherForecast{}, err
	}

	var raw struct {
		Current struct {
			Temperature float64 `json:"temperature_2m"`
			WeatherCode int     `json:"weather_code"`
			WindSpeed   float64 `json:"wind_speed_10m"`
		} `json:"current"`
		Daily struct {
			Time          []string  `json:"time"`
			WeatherCode   []int     `json:"weather_code"`
			TempMax       []float64 `json:"temperature_2m_max"`
			TempMin       []float64 `json:"temperature_2m_min"`
			PrecipProbMax []int     `json:"precipitation_probability_max"`
			PrecipSum     []float64 `json:"precipitation_sum"`
			UVIndexMax    []float64 `json:"uv_index_max"`
		} `json:"daily"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return WeatherForecast{}, fmt.Errorf("decode open-meteo forecast: %w", err)
	}

	fc := WeatherForecast{
		Location:         label,
		Date:             time.Now().In(w.loc).Format("2006-01-02"),
		CurrentTempC:     raw.Current.Temperature,
		CurrentCondition: describeWMOCode(raw.Current.WeatherCode),
		WindKmh:          raw.Current.WindSpeed,
	}
	if len(raw.Daily.Time) > 0 {
		fc.Date = raw.Daily.Time[0]
	}
	if len(raw.Daily.TempMin) > 0 {
		fc.TodayMinC = raw.Daily.TempMin[0]
	}
	if len(raw.Daily.TempMax) > 0 {
		fc.TodayMaxC = raw.Daily.TempMax[0]
	}
	if len(raw.Daily.WeatherCode) > 0 {
		fc.TodayCondition = describeWMOCode(raw.Daily.WeatherCode[0])
	}
	if len(raw.Daily.PrecipProbMax) > 0 {
		fc.RainChancePct = raw.Daily.PrecipProbMax[0]
	}
	if len(raw.Daily.PrecipSum) > 0 {
		fc.PrecipitationMm = raw.Daily.PrecipSum[0]
	}
	if len(raw.Daily.UVIndexMax) > 0 {
		fc.UVIndexMax = raw.Daily.UVIndexMax[0]
	}
	if len(raw.Daily.Time) > 1 {
		if len(raw.Daily.TempMin) > 1 {
			fc.TomorrowMinC = raw.Daily.TempMin[1]
		}
		if len(raw.Daily.TempMax) > 1 {
			fc.TomorrowMaxC = raw.Daily.TempMax[1]
		}
		if len(raw.Daily.WeatherCode) > 1 {
			fc.TomorrowCondition = describeWMOCode(raw.Daily.WeatherCode[1])
		}
		if len(raw.Daily.PrecipProbMax) > 1 {
			fc.TomorrowRainPct = raw.Daily.PrecipProbMax[1]
		}
	}
	return fc, nil
}

func (w *WeatherClient) doGet(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create weather request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := w.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute weather request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httputil.ReadBounded(resp.Body, 512*1024)
	if err != nil {
		return nil, fmt.Errorf("read weather response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("weather api error (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func describeWMOCode(code int) string {
	switch code {
	case 0:
		return "Trời quang"
	case 1:
		return "Ít mây"
	case 2:
		return "Có mây"
	case 3:
		return "Nhiều mây"
	case 45, 48:
		return "Có sương mù"
	case 51, 53, 55, 56, 57:
		return "Mưa phùn nhẹ"
	case 61, 63:
		return "Mưa rào nhẹ đến vừa"
	case 65, 66, 67:
		return "Mưa to"
	case 80, 81, 82:
		return "Mưa rào rải rác"
	case 95, 96, 99:
		return "Mưa dông"
	default:
		return fmt.Sprintf("Mã thời tiết %d", code)
	}
}
