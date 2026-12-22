package me

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxTeamName is the longest team name, as registry.create_team allows.
const maxTeamName = 100

// ErrBadTeamName is a blank name or one longer than maxTeamName.
var ErrBadTeamName = errors.New("a team name of 1 to 100 characters is required")

// CreateTeam opens a team workspace with the person as its owner and an
// administrator, the way a Claude or ChatGPT team is started: a name, nothing
// else. The writing is registry.create_team.
func (s *Store) CreateTeam(ctx context.Context, userID, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxTeamName {
		return "", ErrBadTeamName
	}
	var id string
	if err := s.db.QueryRow(ctx, `SELECT registry.create_team($1::uuid, $2)::text`, userID, name).Scan(&id); err != nil {
		return "", fmt.Errorf("create team: %w", err)
	}
	return id, nil
}
