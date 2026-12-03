import { useEffect, useState } from 'react'
import { api } from '../api/client'
import { useAuth } from '../context/AuthContext'
import Logo from '../components/Logo'
import { INPUT_CLS, BTN_PRIMARY } from '../components/ui'

export default function Login() {
  const { login } = useAuth()
  const [setupRequired, setSetupRequired] = useState(null)
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    api.authCheck().then((r) => setSetupRequired(r.setup_required)).catch(() => setSetupRequired(true))
  }, [])

  const onSubmit = async (e) => {
    e.preventDefault()
    setError('')
    setLoading(true)
    try {
      const fn = setupRequired ? api.authSetup : api.authLogin
      await fn(username, password)
      login() // 登录态已由后端写入 httpOnly cookie
    } catch (err) {
      setError(err.message.includes('请求失败') ? '用户名或密码错误' : err.message)
    } finally {
      setLoading(false)
    }
  }

  if (setupRequired === null) {
    return (
      <div className="flex min-h-dvh items-center justify-center bg-zinc-50 dark:bg-zinc-950">
        <span className="h-5 w-5 animate-spin rounded-full border-2 border-zinc-300 border-t-blue-500 dark:border-zinc-600 dark:border-t-blue-500" />
      </div>
    )
  }

  return (
    <div className="flex min-h-dvh items-center justify-center bg-bento-secondary px-4 dark:bg-zinc-950">
      <div className="w-full max-w-sm space-y-5">
        <div className="text-center">
          <Logo className="mx-auto block h-12 w-12" />
          <h1 className="mt-3 text-xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">Vigil</h1>
          <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
            {setupRequired ? '首次部署，请设置管理员账号' : '请登录以继续'}
          </p>
        </div>

        <form onSubmit={onSubmit} className="space-y-3 rounded-xl border border-zinc-200 bg-white p-4 dark:border-zinc-800 dark:bg-zinc-900">
          <div>
            <label htmlFor="login-username" className="mb-1.5 block text-sm font-medium text-zinc-700 dark:text-zinc-300">用户名</label>
            <input
              id="login-username"
              type="text"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              required
              autoFocus
              className={INPUT_CLS}
              placeholder="请输入用户名"
            />
          </div>
          <div>
            <label htmlFor="login-password" className="mb-1.5 block text-sm font-medium text-zinc-700 dark:text-zinc-300">密码</label>
            <input
              id="login-password"
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              required
              minLength={setupRequired ? 6 : 1}
              className={INPUT_CLS}
              placeholder={setupRequired ? '至少 6 位' : '请输入密码'}
            />
          </div>

          {error && (
            <div className="rounded-xl bg-rose-50 px-3 py-2 text-sm text-rose-600 dark:bg-rose-500/10 dark:text-rose-300">{error}</div>
          )}

          <button
            type="submit"
            disabled={loading || !username || !password}
            className={`${BTN_PRIMARY} w-full`}
          >
            {loading ? '请稍候…' : setupRequired ? '创建管理员' : '登录'}
          </button>
        </form>
      </div>
    </div>
  )
}
