import { useToast } from '../components/Toast'

/**
 * Copies text to the clipboard and says so in a toast. Without a clipboard
 * the text stays where it was shown, selectable, and the page says nothing,
 * unless it gives a message for that case.
 */
export function useCopy() {
  const { notify } = useToast()
  return async (text: string, message: string, failure?: string) => {
    try {
      await navigator.clipboard.writeText(text)
      notify(message)
    } catch {
      if (failure) notify(failure, 'error')
    }
  }
}
