package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

type User struct {
	ID     int    `json:"id"`
	Login  string `json:"login"`
	APIKey string `json:"api_key"`
}

type Project struct {
	ID         int    `json:"id"`
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
}

// CreateUser creates a Redmine user for the given agent and returns it with the API key.
func (c *Client) CreateUser(login, agentName string) (*User, error) {
	payload := map[string]any{
		"user": map[string]any{
			"login":     login,
			"firstname": "Pillar Agent",
			"lastname":  agentName,
			"mail":      fmt.Sprintf("%s@pillar.local", login),
			"password":  generatePassword(),
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	resp, err := c.do(http.MethodPost, "/users.json", body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("create user: status %d: %s", resp.StatusCode, respBody)
	}

	var result struct {
		User struct {
			ID     int    `json:"id"`
			Login  string `json:"login"`
			APIKey string `json:"api_key"`
		} `json:"user"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	// If the API key wasn't returned in the create response, fetch the user to get it.
	apiKey := result.User.APIKey
	if apiKey == "" {
		apiKey, err = c.getUserAPIKey(result.User.ID)
		if err != nil {
			return nil, fmt.Errorf("get api key: %w", err)
		}
	}

	return &User{
		ID:     result.User.ID,
		Login:  result.User.Login,
		APIKey: apiKey,
	}, nil
}

// DeleteUserByLogin finds and deletes a Redmine user by login name.
func (c *Client) DeleteUserByLogin(login string) error {
	userID, err := c.findUserByLogin(login)
	if err != nil {
		return err
	}

	resp, err := c.do(http.MethodDelete, fmt.Sprintf("/users/%d.json", userID), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete user: status %d: %s", resp.StatusCode, respBody)
	}

	return nil
}

// getUserAPIKey fetches a user by ID and returns their API key, creating one if needed.
func (c *Client) getUserAPIKey(userID int) (string, error) {
	resp, err := c.do(http.MethodGet, fmt.Sprintf("/users/%d.json?include=api_key", userID), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("get user: status %d: %s", resp.StatusCode, respBody)
	}

	var result struct {
		User struct {
			APIKey string `json:"api_key"`
		} `json:"user"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	return result.User.APIKey, nil
}

// findUserByLogin looks up a user ID by login name.
func (c *Client) findUserByLogin(login string) (int, error) {
	resp, err := c.do(http.MethodGet, fmt.Sprintf("/users.json?name=%s", login), nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("list users: status %d: %s", resp.StatusCode, respBody)
	}

	var result struct {
		Users []struct {
			ID    int    `json:"id"`
			Login string `json:"login"`
		} `json:"users"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("decode response: %w", err)
	}

	for _, u := range result.Users {
		if u.Login == login {
			return u.ID, nil
		}
	}

	return 0, fmt.Errorf("user %q not found", login)
}

// FindRoleByName returns the role ID for a given role name.
func (c *Client) FindRoleByName(name string) (int, error) {
	resp, err := c.do(http.MethodGet, "/roles.json", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("list roles: status %d: %s", resp.StatusCode, respBody)
	}

	var result struct {
		Roles []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"roles"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("decode response: %w", err)
	}

	for _, r := range result.Roles {
		if strings.EqualFold(r.Name, name) {
			return r.ID, nil
		}
	}

	return 0, fmt.Errorf("role %q not found", name)
}

// ListProjects returns all projects in the Redmine instance.
func (c *Client) ListProjects() ([]Project, error) {
	var allProjects []Project
	offset := 0
	limit := 100

	for {
		resp, err := c.do(http.MethodGet, fmt.Sprintf("/projects.json?offset=%d&limit=%d", offset, limit), nil)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != http.StatusOK {
			respBody, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return nil, fmt.Errorf("list projects: status %d: %s", resp.StatusCode, respBody)
		}

		var result struct {
			Projects   []Project `json:"projects"`
			TotalCount int       `json:"total_count"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decode response: %w", err)
		}
		resp.Body.Close()

		allProjects = append(allProjects, result.Projects...)

		if len(allProjects) >= result.TotalCount {
			break
		}
		offset += limit
	}

	return allProjects, nil
}

// AddMembership adds a user to a project with a given role.
func (c *Client) AddMembership(projectIdentifier string, userID, roleID int) error {
	payload := map[string]any{
		"membership": map[string]any{
			"user_id":  userID,
			"role_ids": []int{roleID},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	resp, err := c.do(http.MethodPost, fmt.Sprintf("/projects/%s/memberships.json", projectIdentifier), body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("add membership: status %d: %s", resp.StatusCode, respBody)
	}

	return nil
}

func (c *Client) do(method, path string, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("X-Redmine-API-Key", c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	return c.httpClient.Do(req)
}

// generatePassword creates a random password for the Redmine user.
// The agent won't use password auth — it uses the API key instead.
func generatePassword() string {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%"
	b := make([]byte, 32)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		b[i] = chars[n.Int64()]
	}
	return string(b)
}
