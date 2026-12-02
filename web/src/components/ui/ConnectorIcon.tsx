import { Bot, Cpu, Eye, GitPullRequest, Globe, Mail, MessageSquare, Plug, Terminal } from "lucide-react";

interface ConnectorIconProps {
  icon?: string;
  className?: string;
}

export function ConnectorIcon({ icon, className = "h-4 w-4" }: ConnectorIconProps) {
  switch (icon) {
    case "eye":
      return <Eye className={className} />;
    case "bot":
      return <Bot className={className} />;
    case "terminal":
      return <Terminal className={className} />;
    case "cpu":
      return <Cpu className={className} />;
    case "mail":
      return <Mail className={className} />;
    case "messageSquare":
      return <MessageSquare className={className} />;
    case "globe":
      return <Globe className={className} />;
    case "gitPullRequest":
      return <GitPullRequest className={className} />;
    default:
      return <Plug className={className} />;
  }
}
