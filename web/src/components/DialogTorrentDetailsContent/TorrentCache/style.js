import styled, { css } from 'styled-components'

import { snakeSettings } from './snakeSettings'

export const ScrollNotification = styled.div`
  margin-top: 10px;
  text-transform: uppercase;
  color: rgba(0, 0, 0, 0.5);
  align-self: center;
`

export const ManualDiskLegend = styled.div`
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 8px;
  font-size: 0.85em;

  > span {
    flex: none;
    width: 8px;
    height: 8px;
  }
`

export const SnakeWrapper = styled.div`
  ${({ isMini, themeType }) => css`
    ${isMini &&
    css`
      display: grid;
      justify-content: center;
      max-height: ${snakeSettings[themeType].mini.cacheMaxHeight}px;
      overflow: auto;
    `}

    canvas {
      display: block;
    }
  `}
`
