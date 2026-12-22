import {
  Activity,
  BarChart3,
  Bell,
  BookOpen,
  Bot,
  Calendar,
  Clock,
  Code2,
  Compass,
  FileText,
  Gamepad2,
  Github,
  Globe,
  Headphones,
  Heart,
  Home,
  Image,
  LayoutGrid,
  List,
  Mail,
  Music,
  Plug,
  Puzzle,
  Radio,
  Settings,
  Star,
  Tag,
  Target,
  Terminal,
  Timer,
  TrendingUp,
  Wallet,
  Zap,
} from 'lucide-react'
import { assetURL } from './runtime'
import type { PluginInfo } from './types'

/** lucide icons a manifest / setPageNav may name (kebab-case); anything else falls back to a puzzle piece. */
const ICONS: Record<string, any> = {
  activity: Activity,
  'bar-chart': BarChart3,
  bell: Bell,
  'book-open': BookOpen,
  bot: Bot,
  calendar: Calendar,
  clock: Clock,
  code: Code2,
  compass: Compass,
  'file-text': FileText,
  gamepad: Gamepad2,
  github: Github,
  globe: Globe,
  headphones: Headphones,
  heart: Heart,
  home: Home,
  image: Image,
  'layout-grid': LayoutGrid,
  list: List,
  mail: Mail,
  music: Music,
  plug: Plug,
  puzzle: Puzzle,
  radio: Radio,
  settings: Settings,
  star: Star,
  tag: Tag,
  target: Target,
  terminal: Terminal,
  timer: Timer,
  'trending-up': TrendingUp,
  wallet: Wallet,
  zap: Zap,
}

/** Icon component for a manifest icon: a lucide name, or a package image path ("icon.svg"). */
export function pluginIcon(p: PluginInfo | undefined, name?: string): any {
  const n = name ?? p?.manifest.contributes?.page?.icon ?? p?.manifest.icon
  const fallback = p?.kind === 'connector' ? Plug : Puzzle
  if (!n) return fallback
  if (p && /\.(svg|png|webp)$/i.test(n)) {
    // A connector's image icon is proxied from its program: only usable while it is reachable.
    if (p.kind === 'connector' && (p.connector?.local_state !== 'enabled' || p.connector?.status.state !== 'ok')) return fallback
    const src = assetURL(p, n)
    const Img = ({ className }: { className?: string }) => <img src={src} alt="" className={className} draggable={false} />
    return Img
  }
  return ICONS[n] || fallback
}
