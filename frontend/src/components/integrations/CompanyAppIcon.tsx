import ConnectionIcon from '../connectors/ConnectionIcon'
import { brandSlugFor } from '../connectors/brandSlug'
import { BrainMark } from '../../products/knowledgebase/BrainMark'

/**
 * A company app's logo: the app's brand mark (a tinted initial when it has none). Brain is the product's own app, so it
 * shows Brain's product mark, not a "B" tile (owner, 9 Dec).
 */
export function CompanyAppIcon({ name, size }: { name: string; size: 'xs' | 'sm' }) {
  if (name.trim().toLowerCase() === 'brain') return <BrainMark title="" className={size === 'xs' ? 'h-5 w-5 rounded-lg' : 'h-9 w-9 rounded-lg'} />
  return <ConnectionIcon icon={brandSlugFor(name)} name={name} size={size} />
}
