package main

import (
	"encoding/json"
	"fmt"
	"log"

	pluginv1 "github.com/robwittman/pillar/gen/proto/pillar/plugin/v1"
)

type redminePlugin struct {
	client      *Client
	defaultRole string
	project     string
}

func (p *redminePlugin) Configure(config map[string]string) error {
	baseURL := config["base_url"]
	apiKey := config["api_key"]

	if baseURL == "" || apiKey == "" {
		return fmt.Errorf("base_url and api_key are required")
	}

	p.defaultRole = config["default_role"]
	if p.defaultRole == "" {
		p.defaultRole = "Editor"
	}

	p.project = config["project"]

	p.client = NewClient(baseURL, apiKey)

	log.Printf("redmine plugin configured: base_url=%s default_role=%s project=%s", baseURL, p.defaultRole, p.project)
	return nil
}

func (p *redminePlugin) OnEvent(event *pluginv1.EventRequest) (*pluginv1.EventResponse, error) {
	switch event.Type {
	case "agent.created":
		return p.handleAgentCreated(event)
	case "agent.deleted":
		return p.handleAgentDeleted(event)
	default:
		return &pluginv1.EventResponse{Success: true}, nil
	}
}

func (p *redminePlugin) handleAgentCreated(event *pluginv1.EventRequest) (*pluginv1.EventResponse, error) {
	var agent struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(event.Data, &agent); err != nil {
		return &pluginv1.EventResponse{
			Success: false,
			Error:   fmt.Sprintf("parse agent data: %v", err),
		}, nil
	}

	login := fmt.Sprintf("pillar-agent-%s", agent.ID)

	user, err := p.client.CreateUser(login, agent.Name)
	if err != nil {
		return &pluginv1.EventResponse{
			Success: false,
			Error:   fmt.Sprintf("create redmine user: %v", err),
		}, nil
	}

	log.Printf("created redmine user %s (id=%d) for agent %s", login, user.ID, agent.ID)

	// Assign the user to project(s) with the configured role.
	if err := p.assignMembership(user.ID); err != nil {
		return &pluginv1.EventResponse{
			Success: false,
			Error:   fmt.Sprintf("assign membership: %v", err),
		}, nil
	}

	attrs, _ := json.Marshal(map[string]any{
		"user_id":  user.ID,
		"login":    user.Login,
		"api_key":  user.APIKey,
		"base_url": p.client.baseURL,
	})

	return &pluginv1.EventResponse{
		Success: true,
		Attributes: []*pluginv1.AttributeWrite{
			{
				AgentId:   agent.ID,
				Namespace: "redmine",
				Value:     attrs,
			},
		},
	}, nil
}

func (p *redminePlugin) handleAgentDeleted(event *pluginv1.EventRequest) (*pluginv1.EventResponse, error) {
	var agent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(event.Data, &agent); err != nil {
		return &pluginv1.EventResponse{
			Success: false,
			Error:   fmt.Sprintf("parse agent data: %v", err),
		}, nil
	}

	login := fmt.Sprintf("pillar-agent-%s", agent.ID)

	if err := p.client.DeleteUserByLogin(login); err != nil {
		return &pluginv1.EventResponse{
			Success: false,
			Error:   fmt.Sprintf("delete redmine user: %v", err),
		}, nil
	}

	log.Printf("deleted redmine user %s for agent %s", login, agent.ID)

	return &pluginv1.EventResponse{Success: true}, nil
}

func (p *redminePlugin) assignMembership(userID int) error {
	roleID, err := p.client.FindRoleByName(p.defaultRole)
	if err != nil {
		return fmt.Errorf("find role %q: %w", p.defaultRole, err)
	}

	if p.project != "" {
		// Assign to the specific configured project.
		return p.client.AddMembership(p.project, userID, roleID)
	}

	// Assign to all projects.
	projects, err := p.client.ListProjects()
	if err != nil {
		return fmt.Errorf("list projects: %w", err)
	}

	for _, proj := range projects {
		if err := p.client.AddMembership(proj.Identifier, userID, roleID); err != nil {
			return fmt.Errorf("add membership to %s: %w", proj.Identifier, err)
		}
		log.Printf("assigned user %d to project %s with role %s", userID, proj.Identifier, p.defaultRole)
	}

	return nil
}
