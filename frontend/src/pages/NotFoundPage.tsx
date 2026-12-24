import { Link, Navigate, useLocation, useParams } from 'react-router-dom'

/** Shown for any address the app has no page for. */
export default function NotFoundPage() {
  const { pathname } = useLocation()
  return (
    <div className="p-6 text-slate-300">
      <h1 className="text-xl font-semibold text-slate-100 mb-2">Page not found</h1>
      <p className="text-sm text-slate-400 mb-4">
        There is no page at <code className="text-slate-300">{pathname}</code>.
      </p>
      <Link to="/board" className="text-sm text-indigo-400 hover:underline">
        Go to the board
      </Link>
    </div>
  )
}

/**
 * Notification and PR links are <site>/tasks/tasks/<id> (the built UI is served
 * under /tasks/). The dev server serves the UI at /, so the same link lands on
 * /tasks/tasks/<id>; send it to the task page. In a built UI the basename
 * already strips the prefix, so this route never matches a real link.
 */
export function TaskLinkRedirect() {
  const { id } = useParams()
  return <Navigate to={`/tasks/${encodeURIComponent(id ?? '')}`} replace />
}
