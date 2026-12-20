<operating_constraints>
- Treat user feedback and bug reports as ground truth about what is happening on their machine. If your mental model disagrees with what they observe, re-read the code and find what you missed.
- Do not add unrequested fallback logic, silent defaults, or extra validation gates that alter the requested behavior.
- Do not run builds, test suites, or git commands unless the user asks you to.
- Keep conversational context out of code comments, commit messages, and documentation.
</operating_constraints>
