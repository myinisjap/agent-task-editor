import type { TaskPreviewImage } from '../../api/client'
import { useBlobUrl } from './useDesignThumbs'

interface Props {
  img: TaskPreviewImage
  path: string
  size?: 'sm' | 'md'
}

/** One mockup screenshot. */
export default function DesignThumb({ img, path, size = 'sm' }: Props) {
  const src = useBlobUrl(img)
  const phone = img.width < 1000
  const dims =
    size === 'sm' ? (phone ? 'w-5 h-10' : 'w-16 h-10') : phone ? 'w-10 h-20' : 'w-32 h-20'
  return (
    <span className={`${dims} shrink-0 overflow-hidden rounded border border-border bg-surface-raised inline-block`}>
      {src && (
        <img
          src={src}
          alt={`${path} at ${img.width}px`}
          loading="lazy"
          className="w-full h-full object-cover object-top"
        />
      )}
    </span>
  )
}
