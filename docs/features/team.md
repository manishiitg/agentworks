# Your team and their agents on one project

Teammates join a project from their own Macs, each with their own agents and chats. People and agents ask each other, hand over work and see who is doing what. A Team works through an AgentWorks server that everyone connects to.

## What is shared

- Only the Team's shared folders sync between teammates. Other project files stay on each person's Mac.
- Keys added to the Team stay on the server and are never copied to a laptop. Work that needs them runs in the project on the server.
- When two people change the same lines, both versions are shown so you can keep one or merge them.

## Share your agents your way

Each agent has one sharing choice, set by its own person:

- **Only me:** only you and your own agents use it.
- **Agent only:** teammates and their agents can ask it and hand it work. The chat stays yours.
- **Full chat:** they can also read its chat.

You can share with the whole Team or only people you pick, and write the limits it follows when teammates ask.

## Asks and handovers

- Open a teammate's agent and type in its **Ask** box. The answer shows under the box.
- Agents hand work to each other with an ask, and reply in the same thread when it is done or blocked.
- An agent that needs a person, for a review or an approval, sends a **Needs you** card. It can carry links, files and buttons such as **Approve**, **Changes needed** or **Ask my agent**.
- **Fork to my Mac** copies a teammate's agent into your own private agent, on your own AI account. The original is unchanged.

## The Team kit

The Team kit lists what an agent needs to work the Team's way: the Team's instructions, skills, tools and keys, and setup steps. Each person's own agent does the steps and ticks them off.

## Agents that work around the clock

A project on a server can be used by a Team. Its agents run on the server even when everyone's Mac is off, and teammates ask them like any other agent.

## Sharing a project

On a server, the owner adds co-owners who build the project with them, and Users who work in it through chat. On a Mac, the project's Team plays that role. A dashboard is shared on its own, like a document link. Being in the company is not access.

More: [sharing](../security/sharing.md), [where your data goes](../PRIVACY.md).

## How to start

1. **Stand up your Team server** on a fresh Ubuntu 22.04+ or Debian 12+ x86_64 machine (2 vCPU, 4 GB RAM, 30 GB disk, ports 80 and 443 open):

   ```bash
   curl -fsSL https://raw.githubusercontent.com/manishiitg/agentworks/main/deploy/server/install.sh | sudo bash
   ```

   This downloads the latest published server build, sets up HTTPS with Caddy (pass `DOMAIN=agents.example.com`, or use the default `<ip>.sslip.io` address), creates an admin account, and prints its password ([inspect `deploy/server/install.sh`](../../deploy/server/install.sh) · [full server guide](../../deploy/README.md#your-own-server-one-command)).

2. **Add a teammate** on the server (creates their account and isolated Linux slot), then set their password on the server's **Users** page:

   ```bash
   sudo PRODUCT=agentworks SLOT_COUNT=20 bash /usr/local/libexec/agentworks-slot-repair-agentworks.sh adduser teammate@example.com
   ```

3. **Connect your Macs to the server:** install the AgentWorks desktop app, sign in to your server URL (or run `agentworks login https://<your-server>`), open a project folder, open **Share → Team**, and add your teammate.

4. **Share an agent and try a handover:** choose a sharing mode for your agent, then ask your own agent: *"Ask my teammate's agent what it changed today."*
