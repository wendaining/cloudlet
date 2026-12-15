package database

import (
	"fmt"

	"gorm.io/gorm"
)

// ProjectRouteTarget stores one ordered upstream for a project route. Routes
// without rows use ProjectRoute.Target as their single upstream.
type ProjectRouteTarget struct {
	RouteID string `gorm:"primaryKey"`
	Ordinal int    `gorm:"primaryKey"`
	Target  string
}

func (ProjectRouteTarget) TableName() string { return "project_route_targets" }

func routeTargets(tx *gorm.DB, route ProjectRoute) ([]string, error) {
	var targets []string
	if err := tx.Model(&ProjectRouteTarget{}).
		Where("route_id = ?", route.ID).
		Order("ordinal ASC").
		Pluck("target", &targets).Error; err != nil {
		return nil, fmt.Errorf("read route %s upstream targets: %w", route.ID, err)
	}
	if len(targets) == 0 && route.Target != "" {
		return []string{route.Target}, nil
	}
	return targets, nil
}

func replaceRouteTargets(tx *gorm.DB, routeID string, targets []string) error {
	if err := tx.Where("route_id = ?", routeID).Delete(&ProjectRouteTarget{}).Error; err != nil {
		return fmt.Errorf("clear route %s upstream targets: %w", routeID, err)
	}
	for index, target := range targets {
		record := ProjectRouteTarget{RouteID: routeID, Ordinal: index, Target: target}
		if err := tx.Create(&record).Error; err != nil {
			return fmt.Errorf("store route %s upstream target %d: %w", routeID, index, err)
		}
	}
	return nil
}

func attachRouteTargets(tx *gorm.DB, routes []ProjectRoute) error {
	if len(routes) == 0 {
		return nil
	}
	ids := make([]string, len(routes))
	for index := range routes {
		ids[index] = routes[index].ID
	}
	var records []ProjectRouteTarget
	if err := tx.Where("route_id IN ?", ids).Order("route_id, ordinal").Find(&records).Error; err != nil {
		return fmt.Errorf("read project route upstream targets: %w", err)
	}
	targets := make(map[string][]string)
	for _, record := range records {
		targets[record.RouteID] = append(targets[record.RouteID], record.Target)
	}
	for index := range routes {
		if values := targets[routes[index].ID]; len(values) > 0 {
			routes[index].Targets = values
		} else if routes[index].Target != "" {
			routes[index].Targets = []string{routes[index].Target}
		}
	}
	return nil
}
