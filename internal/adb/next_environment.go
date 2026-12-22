package adb

import "modavd/internal/engine"

func (c *Client) serverEnv(port int) []string {
	env := c.Env()
	if engine.Next.Runtime().Process == engine.DarwinNextProcess && port != c.Root.AdbServerPort() {
		env = c.Root.NextEnvironment(env, port)
	}
	return env
}
